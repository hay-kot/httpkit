package extract

import (
	"encoding"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
)

// ErrNoBody is returned by Body and BodyStrict when the request has no body.
var ErrNoBody = errors.New("request body is empty")

// BodyError reports a request body that is not valid JSON for the target type,
// such as malformed JSON or a value of the wrong shape at the top level.
//
// Error returns a fixed message that is safe to send to the client. Unwrap
// returns the decoder error.
type BodyError struct {
	Err error
}

func (e *BodyError) Error() string {
	return "invalid request body"
}

func (e *BodyError) Unwrap() error {
	return e.Err
}

// FieldError reports a problem with one field of the request.
type FieldError struct {
	// Field is the dotted path to the field using JSON names, such as
	// "items.name". For type errors it is the path encoding/json reports;
	// recent Go versions include slice indexes ("items.0.name"). For an
	// unknown field it is only the key, because encoding/json reports no path.
	//
	// The value comes from keys the client sent, so escape it before putting
	// it into HTML.
	Field string `json:"field"`
	// Message is safe to send to the client, such as "must be a number".
	Message string `json:"message"`
}

// FieldErrors is returned for problems tied to specific fields: a JSON value of
// the wrong type, an unknown field in BodyStrict, or anything a validator
// returns. Validators may return it themselves so an error middleware can
// render every field problem the same way.
type FieldErrors []FieldError

func (fe FieldErrors) Error() string {
	parts := make([]string, len(fe))
	for i, f := range fe {
		parts[i] = f.Field + ": " + f.Message
	}
	return "invalid fields: " + strings.Join(parts, "; ")
}

// Validator is implemented by request types that check themselves. Body calls
// Validate after decoding, with a value or pointer receiver.
type Validator interface {
	Validate() error
}

// ValidateFunc validates a decoded value. v is a pointer to the value, also
// when the Body type parameter is itself a pointer.
type ValidateFunc func(v any) error

var validateFn ValidateFunc

// SetValidator sets a function that Body and BodyStrict call on every decoded
// value before its Validate method, for example a go-playground/validator
// wrapper. Pass nil to remove it. It is not safe to call concurrently with
// request handling, so set it once at startup.
func SetValidator(fn ValidateFunc) {
	validateFn = fn
}

// Body decodes the JSON request body into a T and validates it with the
// SetValidator function and then T's Validate method, when either exists. The
// body must hold exactly one JSON value. When T is a pointer type, a body of
// null gives ErrNoBody, and validation runs on the value it points to.
//
// Errors:
//   - ErrNoBody when the body is empty.
//   - FieldErrors when a field has a JSON value of the wrong type.
//   - *BodyError for any other problem with the JSON, including data after
//     the first value.
//   - The error from reading r.Body, unchanged, when the read fails. That
//     includes *http.MaxBytesError when the body is over an
//     http.MaxBytesReader limit, as well as client disconnects and timeouts.
//   - The validator's error, unchanged, when validation fails.
//
// Body does not limit the body size. Wrap r.Body with http.MaxBytesReader to
// do that.
func Body[T any](r *http.Request) (T, error) {
	return decodeBody[T](r, false)
}

// BodyStrict is Body, but a field in the body that T does not have is an
// error: FieldErrors with the message "unknown field".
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

// readErrRecorder keeps the last read error so decodeError can tell a failed
// read, which is not the client's JSON at fault, from a decode failure.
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

	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" && typeErr.Type != nil {
		return FieldErrors{{Field: typeErr.Field, Message: typeMessage(typeErr)}}
	}

	if field, ok := unknownField(err); ok {
		return FieldErrors{{Field: field, Message: "unknown field"}}
	}

	return &BodyError{Err: err}
}

// unknownField parses the error DisallowUnknownFields produces. encoding/json
// has no typed error for it, so matching the text is the only option.
func unknownField(err error) (string, bool) {
	rest, ok := strings.CutPrefix(err.Error(), "json: unknown field ")
	if !ok {
		return "", false
	}

	field, uerr := strconv.Unquote(rest)
	if uerr != nil {
		return "", false
	}

	return field, true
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

func typeMessage(err *json.UnmarshalTypeError) string {
	kind := jsonKind(err.Type)

	// A number that does not fit the field, such as 1.5 or 1e20 for an int.
	if kind == kindNumber && strings.HasPrefix(err.Value, "number") {
		if isInt(err.Type) {
			return "must be a whole number in range"
		}
		return "must be a number in range"
	}

	return "must be " + kind
}

const kindNumber = "a number"

var textUnmarshaler = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

func jsonKind(t reflect.Type) string {
	t = deref(t)

	// Types such as IDs and dates decode from JSON strings even when their Go
	// kind is an array or a struct.
	if reflect.PointerTo(t).Implements(textUnmarshaler) {
		return "text"
	}

	// encoding/json decodes []byte from a base64 string.
	if t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 {
		return "text"
	}

	switch t.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return kindNumber
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Slice, reflect.Array:
		return "a list"
	default:
		return "an object"
	}
}

func isInt(t reflect.Type) bool {
	switch deref(t).Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return true
	default:
		return false
	}
}

func deref(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}
