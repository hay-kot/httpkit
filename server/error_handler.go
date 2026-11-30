package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/hay-kot/httpkit/errchain"
	"github.com/hay-kot/httpkit/extract"
)

// ErrorMapper turns an application error into a response. It returns false,
// or a nil builder, when it does not handle err. Without a Msg on the builder,
// the client gets the error's own text.
type ErrorMapper func(err error) (*ErrorBuilder, bool)

// ErrorLogger logs the errors ErrorHandler handles. *slog.Logger implements it.
type ErrorLogger interface {
	LogAttrs(ctx context.Context, level slog.Level, msg string, attrs ...slog.Attr)
}

type errorHandlerOpts struct {
	mappers []ErrorMapper
	logger  ErrorLogger
}

type ErrorHandlerOptFunc func(*errorHandlerOpts)

// WithErrorMappers adds mappers. They run in order, and the first that
// handles the error wins.
func WithErrorMappers(mappers ...ErrorMapper) ErrorHandlerOptFunc {
	return func(o *errorHandlerOpts) {
		o.mappers = append(o.mappers, mappers...)
	}
}

// WithErrorLogger logs every handled error: at Error level for a 5xx status,
// and at Debug level otherwise.
func WithErrorLogger(l ErrorLogger) ErrorHandlerOptFunc {
	return func(o *errorHandlerOpts) {
		o.logger = l
	}
}

// ErrorHandler returns an errchain.ErrorHandler that writes an ErrorResp JSON
// body for the error a handler returns. The first matching rule applies:
//
//  1. The handler already started the response, or returned a ResponseError:
//     nothing is written.
//  2. *http.MaxBytesError: 413.
//  3. extract.FieldErrors: 422, with a field-to-message map in data.
//  4. *extract.ParamError, *extract.BodyError, extract.ErrNoBody: 400.
//  5. The mappers.
//  6. 500 "internal server error".
//
// A mapper status outside 200-999 becomes a 500.
func ErrorHandler(opts ...ErrorHandlerOptFunc) errchain.ErrorHandler {
	o := errorHandlerOpts{}
	for _, opt := range opts {
		opt(&o)
	}

	return func(h errchain.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := NewStatusRecorder(w)

			err := h.ServeHTTP(rec, r)
			if err == nil {
				return
			}

			if rec.Written() || IsResponseError(err) {
				o.log(r, err, rec.Status())
				return
			}

			bldr := o.response(err)
			// net/http panics on a status outside 100-999, and sends 1xx as an
			// informational response followed by an implicit 200.
			if bldr.status < 200 || bldr.status > 999 {
				bldr.Status(http.StatusInternalServerError)
			}

			if werr := bldr.Write(r.Context(), rec); !IsResponseError(werr) {
				err = fmt.Errorf("%w; writing the error response failed: %w", err, werr)
				if !rec.Written() {
					writeFallbackError(rec)
				}
			}

			o.log(r, err, rec.Status())
		})
	}
}

func (o *errorHandlerOpts) response(err error) *ErrorBuilder {
	if bldr := builtinResponse(err, err); bldr != nil {
		return bldr
	}

	for _, m := range o.mappers {
		if bldr, ok := m(err); ok && bldr != nil {
			return bldr
		}
	}

	return Err(err).Status(http.StatusInternalServerError).Msg("internal server error")
}

// builtinResponse walks the error chain once, in the same order as errors.As,
// and matches each error with one type switch. A chain of errors.As calls
// walks the chain once for each type and allocates a target for each.
func builtinResponse(orig, err error) *ErrorBuilder {
	for err != nil {
		switch e := err.(type) { //nolint:errorlint // the loop walks the chain itself
		case *http.MaxBytesError:
			return Err(orig).Status(http.StatusRequestEntityTooLarge).Msg("request body too large")
		case extract.FieldErrors:
			return fieldErrorResponse(orig, e)
		case *extract.FieldErrors:
			if e != nil {
				return fieldErrorResponse(orig, *e)
			}
		case *extract.ParamError, *extract.BodyError:
			return Err(orig).Status(http.StatusBadRequest).Msg(e.Error())
		case interface{ Unwrap() []error }:
			for _, inner := range e.Unwrap() {
				if bldr := builtinResponse(orig, inner); bldr != nil {
					return bldr
				}
			}
			return nil
		}

		if err == extract.ErrNoBody { //nolint:errorlint // the loop walks the chain itself
			return Err(orig).Status(http.StatusBadRequest).Msg(err.Error())
		}

		err = errors.Unwrap(err)
	}

	return nil
}

func fieldErrorResponse(err error, fields extract.FieldErrors) *ErrorBuilder {
	data := make(map[string]string, len(fields))
	for _, f := range fields {
		if prev, ok := data[f.Field]; ok {
			data[f.Field] = prev + "; " + f.Message
			continue
		}
		data[f.Field] = f.Message
	}

	return Err(err).Status(http.StatusUnprocessableEntity).Msg("invalid request").Data(data)
}

var fallbackErrorBody = []byte(`{"message":"internal server error","statusCode":500}`)

func writeFallbackError(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write(fallbackErrorBody)
}

func (o *errorHandlerOpts) log(r *http.Request, err error, status int) {
	if o.logger == nil {
		return
	}

	level := slog.LevelDebug
	if status >= http.StatusInternalServerError {
		level = slog.LevelError
	}

	attrs := []slog.Attr{
		slog.String("method", r.Method),
		slog.String("path", r.URL.Path),
		slog.Int("status", status),
		slog.Any("error", err),
	}
	if id := requestIDFunc(r.Context()); id != "" {
		attrs = append(attrs, slog.String("request_id", id))
	}

	o.logger.LogAttrs(r.Context(), level, "request error", attrs...)
}
