package extract

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

// Body decodes the JSON request body into a new T and validates it. T must
// not be a pointer type, or validation does not run; use BodyInto for that.
// See BodyInto for the errors.
func Body[T any](r *http.Request) (T, error) {
	var v T
	err := BodyInto(r, &v)
	return v, err
}

// BodyStrict is Body, but a field that T does not have gives a *BodyError.
func BodyStrict[T any](r *http.Request) (T, error) {
	var v T
	err := BodyStrictInto(r, &v)
	return v, err
}

// BodyInto decodes the JSON request body into dst, then validates dst with the
// SetValidator function and its Validate method. The body must hold exactly
// one JSON value. Fields the body does not have keep their value in dst.
//
// Errors:
//   - ErrNoBody when the body is empty.
//   - *BodyError when the JSON is malformed, does not fit dst, or has data
//     after the first value.
//   - The read error, unchanged, when reading r.Body fails, such as
//     *http.MaxBytesError.
//   - The validation error, unchanged.
func BodyInto[T any](r *http.Request, dst *T) error {
	return decodeBody(r, dst, false)
}

// BodyStrictInto is BodyInto, but a field that dst does not have gives a
// *BodyError.
func BodyStrictInto[T any](r *http.Request, dst *T) error {
	return decodeBody(r, dst, true)
}

func decodeBody(r *http.Request, dst any, strict bool) error {
	if r.Body == nil {
		return ErrNoBody
	}

	body := &readErrRecorder{r: r.Body}
	dec := json.NewDecoder(body)
	if strict {
		dec.DisallowUnknownFields()
	}

	if err := dec.Decode(dst); err != nil {
		return decodeError(err, body.err)
	}

	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if body.err != nil {
			return body.err
		}
		return &BodyError{Err: errors.New("unexpected data after the JSON value")}
	}

	return validate(dst)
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

// validate runs the SetValidator function, then the Validate method of v,
// which is a pointer so that both value and pointer receivers match.
func validate(v any) error {
	if validateFn != nil {
		if err := validateFn(v); err != nil {
			return err
		}
	}

	if val, ok := v.(Validator); ok {
		return val.Validate()
	}

	return nil
}
