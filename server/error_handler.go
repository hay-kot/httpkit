package server

import (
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
// DefaultErrorMapper to keep the rules for extract errors. Put app mappers
// first, so they can override those rules:
//
//	server.WithErrorMappers(notFound, server.DefaultErrorMapper)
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
//  2. The mappers, in order. Without WithErrorMappers, DefaultErrorMapper.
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

var defaultMappers = []ErrorMapper{DefaultErrorMapper}

// DefaultErrorMapper handles the errors of the extract package and request
// size limits. The first matching rule applies, and a rule matches anywhere in
// the error chain, as errors.As and errors.Is do:
//
//  1. *http.MaxBytesError: 413.
//  2. extract.FieldErrors: 422, with a field-to-message map in data.
//  3. *extract.ParamError, *extract.BodyError, extract.ErrNoBody: 400.
func DefaultErrorMapper(err error) (*ErrorBuilder, bool) {
	bldr := builtinResponse(err)
	return bldr, bldr != nil
}

// builtinResponse applies the built-in rules in order. Each rule matches
// anywhere in the chain, as errors.As and errors.Is do, so the rule order
// decides, not the wrap order, and custom As and Is methods take part.
func builtinResponse(err error) *ErrorBuilder {
	var m ruleMatches
	m.walk(err)

	switch {
	case m.found&foundTooLarge != 0:
		return Err(err).Status(http.StatusRequestEntityTooLarge).Msg("request body too large")
	case m.found&foundFields != 0:
		return fieldErrorResponse(err, m.fields)
	case m.found&foundFieldsPtr != 0 && m.fieldsPtr != nil:
		return fieldErrorResponse(err, *m.fieldsPtr)
	case m.found&foundParam != 0:
		return Err(err).Status(http.StatusBadRequest).Msg(m.param.Error())
	case m.found&foundBody != 0:
		return Err(err).Status(http.StatusBadRequest).Msg(m.body.Error())
	case m.noBody:
		return Err(err).Status(http.StatusBadRequest).Msg(extract.ErrNoBody.Error())
	}

	return nil
}

const (
	foundTooLarge = 1 << iota
	foundFields
	foundFieldsPtr
	foundParam
	foundBody
)

// ruleMatches holds, for each built-in rule, the first error in the chain
// that errors.As would return for it. One walk fills all of them, where a
// switch of errors.As calls walks the chain once for each rule and makes each
// target escape to the heap.
type ruleMatches struct {
	found     uint8
	noBody    bool
	tooLarge  *http.MaxBytesError
	fields    extract.FieldErrors
	fieldsPtr *extract.FieldErrors
	param     *extract.ParamError
	body      *extract.BodyError
}

// walk visits the chain in the order errors.As does. It stops early once the
// first rule matches, because no later rule can win then.
func (m *ruleMatches) walk(err error) bool {
	for err != nil {
		m.match(err)
		if m.found&foundTooLarge != 0 {
			return true
		}

		switch x := err.(type) { //nolint:errorlint // this is the errors.As walk
		case interface{ Unwrap() error }:
			err = x.Unwrap()
		case interface{ Unwrap() []error }:
			for _, inner := range x.Unwrap() {
				if inner != nil && m.walk(inner) {
					return true
				}
			}
			return false
		default:
			return false
		}
	}
	return false
}

func (m *ruleMatches) match(err error) {
	switch e := err.(type) { //nolint:errorlint // this is the errors.As walk
	case *http.MaxBytesError:
		m.setTooLarge(e)
	case extract.FieldErrors:
		if m.found&foundFields == 0 {
			m.fields, m.found = e, m.found|foundFields
		}
	case *extract.FieldErrors:
		if m.found&foundFieldsPtr == 0 {
			m.fieldsPtr, m.found = e, m.found|foundFieldsPtr
		}
	case *extract.ParamError:
		if m.found&foundParam == 0 {
			m.param, m.found = e, m.found|foundParam
		}
	case *extract.BodyError:
		if m.found&foundBody == 0 {
			m.body, m.found = e, m.found|foundBody
		}
	}

	if !m.noBody && err == extract.ErrNoBody { //nolint:errorlint // this is the errors.Is walk
		m.noBody = true
	}

	if x, ok := err.(interface{ As(any) bool }); ok {
		m.matchAs(x)
	}
	if x, ok := err.(interface{ Is(error) bool }); ok && !m.noBody && x.Is(extract.ErrNoBody) {
		m.noBody = true
	}
}

func (m *ruleMatches) setTooLarge(e *http.MaxBytesError) {
	if m.found&foundTooLarge == 0 {
		m.tooLarge, m.found = e, m.found|foundTooLarge
	}
}

// matchAs offers each rule that has no match yet to a custom As method, as
// errors.As does. The targets only reach the heap on this path.
func (m *ruleMatches) matchAs(x interface{ As(any) bool }) {
	if m.found&foundTooLarge == 0 {
		var t *http.MaxBytesError
		if x.As(&t) {
			m.setTooLarge(t)
		}
	}
	if m.found&foundFields == 0 {
		var t extract.FieldErrors
		if x.As(&t) {
			m.fields, m.found = t, m.found|foundFields
		}
	}
	if m.found&foundFieldsPtr == 0 {
		var t *extract.FieldErrors
		if x.As(&t) {
			m.fieldsPtr, m.found = t, m.found|foundFieldsPtr
		}
	}
	if m.found&foundParam == 0 {
		var t *extract.ParamError
		if x.As(&t) {
			m.param, m.found = t, m.found|foundParam
		}
	}
	if m.found&foundBody == 0 {
		var t *extract.BodyError
		if x.As(&t) {
			m.body, m.found = t, m.found|foundBody
		}
	}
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
