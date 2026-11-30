package server

import (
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

type errorHandlerOpts struct {
	mappers    []ErrorMapper
	mappersSet bool
	logger     *slog.Logger
}

type ErrorHandlerOptFunc func(*errorHandlerOpts)

// WithErrorMappers sets the mappers. They run in order, and the first that
// handles the error wins. The list replaces the default, so include
// RequestErrorMapper to keep its rules. Put app mappers first, so they can
// override it:
//
//	server.WithErrorMappers(validationErrors, notFound, server.RequestErrorMapper)
func WithErrorMappers(mappers ...ErrorMapper) ErrorHandlerOptFunc {
	return func(o *errorHandlerOpts) {
		o.mappers = append(o.mappers, mappers...)
		o.mappersSet = true
	}
}

// WithErrorLogger logs every handled error to h: at Error level for a 5xx
// status, and at Info level otherwise. Pass logger.Handler() for a
// *slog.Logger, or an adapter such as zerolog.NewSlogHandler.
func WithErrorLogger(h slog.Handler) ErrorHandlerOptFunc {
	return func(o *errorHandlerOpts) {
		o.logger = nil
		if h != nil {
			o.logger = slog.New(h)
		}
	}
}

// ErrorHandler returns an errchain.ErrorHandler that writes an ErrorResp JSON
// body for the error a handler returns:
//
//  1. The handler already started the response, or returned a ResponseError:
//     nothing is written.
//  2. The mappers, in order. Without WithErrorMappers, RequestErrorMapper.
//  3. 500 "internal server error".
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
	mappers := o.mappers
	if !o.mappersSet {
		mappers = defaultMappers
	}

	for _, m := range mappers {
		if bldr, ok := m(err); ok && bldr != nil {
			return bldr
		}
	}

	return Err(err).Status(http.StatusInternalServerError).Msg("internal server error")
}

var defaultMappers = []ErrorMapper{RequestErrorMapper}

// RequestErrorMapper handles errors from reading the request:
//
//   - *http.MaxBytesError: 413.
//   - *extract.ParamError, *extract.QueryError, *extract.BodyError,
//     extract.ErrNoBody: 400.
func RequestErrorMapper(err error) (*ErrorBuilder, bool) {
	if _, ok := as[*http.MaxBytesError](err); ok {
		return Err(err).Status(http.StatusRequestEntityTooLarge).Msg("request body too large"), true
	}
	if param, ok := as[*extract.ParamError](err); ok {
		return Err(err).Status(http.StatusBadRequest).Msg(param.Error()), true
	}
	if query, ok := as[*extract.QueryError](err); ok {
		return Err(err).Status(http.StatusBadRequest).Msg(query.Error()), true
	}
	if body, ok := as[*extract.BodyError](err); ok {
		return Err(err).Status(http.StatusBadRequest).Msg(body.Error()), true
	}
	if errors.Is(err, extract.ErrNoBody) {
		return Err(err).Status(http.StatusBadRequest).Msg(extract.ErrNoBody.Error()), true
	}
	return nil, false
}

// as is errors.AsType from Go 1.26. Its target reaches the heap only when as
// runs, so a check that does not run does not allocate.
func as[T error](err error) (T, bool) {
	var target T
	ok := errors.As(err, &target)
	return target, ok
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

	level := slog.LevelInfo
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
