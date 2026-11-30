package extract

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
)

// ErrNoBody is returned when the request has no body.
var ErrNoBody = errors.New("request body is empty")

// BodyError is returned when the body is not valid JSON for the target type.
// Unwrap returns the encoding/json error.
type BodyError struct {
	Err error
}

func (e *BodyError) Error() string {
	return "invalid request body"
}

func (e *BodyError) Unwrap() error {
	return e.Err
}

// FieldError is a problem with one field of the request.
type FieldError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// FieldErrors is a list of field problems.
type FieldErrors []FieldError

func (fe FieldErrors) Error() string {
	parts := make([]string, len(fe))
	for i, f := range fe {
		parts[i] = f.Field + ": " + f.Message
	}
	return "invalid fields: " + strings.Join(parts, "; ")
}

// Validator is implemented by request types that check themselves.
type Validator interface {
	Validate() error
}

// ValidateFunc validates a decoded value. v is a pointer to the value.
type ValidateFunc func(v any) error

var validateFn ValidateFunc

// SetValidator sets a function that runs on every decoded value before its
// Validate method. Pass nil to remove it. Set it once at startup: it is not
// safe to call while requests are handled.
func SetValidator(fn ValidateFunc) {
	validateFn = fn
}

// Body decodes the JSON request body into a T, then validates it with the
// SetValidator function and T's Validate method. The body must hold exactly
// one JSON value. When T is a pointer type, a body of null gives ErrNoBody.
//
// Errors:
//   - ErrNoBody when the body is empty.
//   - *BodyError when the JSON is malformed, does not fit T, or has data after
//     the first value.
//   - The read error, unchanged, when reading r.Body fails, such as
//     *http.MaxBytesError.
//   - The validation error, unchanged.
func Body[T any](r *http.Request) (T, error) {
	return decodeBody[T](r, false)
}

// BodyStrict is Body, but a field that T does not have gives a *BodyError.
func BodyStrict[T any](r *http.Request) (T, error) {
	return decodeBody[T](r, true)
}

func decodeBody[T any](r *http.Request, strict bool) (T, error) {
	var v T

	if r.Body == nil {
		return v, ErrNoBody
	}

	body := &readErrRecorder{r: r.Body}
	dec := json.NewDecoder(body)
	if strict {
		dec.DisallowUnknownFields()
	}

	if err := dec.Decode(&v); err != nil {
		return v, decodeError(err, body.err)
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if body.err != nil {
			return v, body.err
		}
		return v, &BodyError{Err: errors.New("unexpected data after the JSON value")}
	}

	return v, validate(&v)
}

// readErrRecorder keeps the read error, so a failed read, such as a client
// disconnect, is not reported as bad JSON.
type readErrRecorder struct {
	r   io.Reader
	err error
}

func (e *readErrRecorder) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		e.err = err
	}
	return n, err
}

func decodeError(err, readErr error) error {
	if readErr != nil {
		return readErr
	}
	if errors.Is(err, io.EOF) {
		return ErrNoBody
	}
	return &BodyError{Err: err}
}

func validate[T any](v *T) error {
	target := any(v)
	if rv := reflect.ValueOf(v).Elem(); rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ErrNoBody
		}
		target = rv.Interface()
	}

	if validateFn != nil {
		if err := validateFn(target); err != nil {
			return err
		}
	}

	if val, ok := target.(Validator); ok {
		return val.Validate()
	}

	return nil
}
