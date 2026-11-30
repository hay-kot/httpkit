package server

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/hay-kot/httpkit/errchain"
	"github.com/hay-kot/httpkit/extract"
)

// ErrorMapper turns an application error into a response. It returns false,
// or a nil builder, when it does not handle err, and the next mapper runs.
//
// Set a message with Msg on the returned builder. Without one, ErrorBuilder
// sends the error's own text, which can hold internal details.
type ErrorMapper func(err error) (*ErrorBuilder, bool)

// ErrorHandlerConfig configures ErrorHandler.
type ErrorHandlerConfig struct {
	// Mappers handle application errors. They run in order after the built-in
	// rules and before the fallback 500; the first one that returns true wins.
	Mappers []ErrorMapper

	// Log, when set, is called once for every error a handler returns. status
	// is the status code the response went out with. err is the handler's
	// error; when writing the error response also fails, err wraps both
	// errors.
	Log func(r *http.Request, err error, status int)
}

// ErrorHandler returns an errchain.ErrorHandler that writes a server.ErrorResp
// JSON body for every error a handler returns. It applies the first rule that
// matches:
//
//  1. ResponseError, or any error after the handler started the response
//     (set a status, wrote body bytes or flushed): nothing more is written, so
//     the client never gets a second response appended to the first.
//  2. *http.MaxBytesError: 413 "request body too large".
//  3. extract.FieldErrors: 422 "invalid request", with a field-to-message map
//     in data. Messages for the same field are joined with "; ".
//  4. *extract.ParamError, *extract.BodyError, extract.ErrNoBody: 400 with the
//     error's own message.
//  5. cfg.Mappers, in order.
//  6. 500 "internal server error". The message never includes the error text.
//
// A mapper status outside 200-999 becomes a 500. net/http panics on a status
// outside 100-999, and sends a 1xx status as an informational response
// followed by an implicit 200.
// When the error body cannot be encoded, a fixed 500 body goes out instead, so
// the client never gets an empty 200.
func ErrorHandler(cfg ErrorHandlerConfig) errchain.ErrorHandler {
	return func(h errchain.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := NewStatusRecorder(w)

			err := h.ServeHTTP(rec, r)
			if err == nil {
				return
			}

			if rec.Written() || IsResponseError(err) {
				logError(cfg, r, err, rec.Status())
				return
			}

			bldr := errorResponse(cfg.Mappers, err)
			if bldr.status < 200 || bldr.status > 999 {
				bldr.Status(http.StatusInternalServerError)
			}

			if werr := bldr.Write(r.Context(), rec); !IsResponseError(werr) {
				err = fmt.Errorf("%w; writing the error response failed: %w", err, werr)
				if !rec.Written() {
					writeFallbackError(rec)
				}
			}

			logError(cfg, r, err, rec.Status())
		})
	}
}

func errorResponse(mappers []ErrorMapper, err error) *ErrorBuilder {
	var (
		tooLarge  *http.MaxBytesError
		fields    extract.FieldErrors
		fieldsPtr *extract.FieldErrors
		param     *extract.ParamError
		body      *extract.BodyError
	)

	switch {
	case errors.As(err, &tooLarge):
		return Err(err).Status(http.StatusRequestEntityTooLarge).Msg("request body too large")
	case errors.As(err, &fields):
		return fieldErrorResponse(err, fields)
	case errors.As(err, &fieldsPtr) && fieldsPtr != nil:
		return fieldErrorResponse(err, *fieldsPtr)
	case errors.As(err, &param):
		return Err(err).Status(http.StatusBadRequest).Msg(param.Error())
	case errors.As(err, &body):
		return Err(err).Status(http.StatusBadRequest).Msg(body.Error())
	case errors.Is(err, extract.ErrNoBody):
		return Err(err).Status(http.StatusBadRequest).Msg(extract.ErrNoBody.Error())
	}

	for _, m := range mappers {
		if bldr, ok := m(err); ok && bldr != nil {
			return bldr
		}
	}

	return Err(err).Status(http.StatusInternalServerError).Msg("internal server error")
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

func logError(cfg ErrorHandlerConfig, r *http.Request, err error, status int) {
	if cfg.Log != nil {
		cfg.Log(r, err, status)
	}
}
