package extract

import (
	"net/http"
	"strconv"
)

// ParamError reports a path parameter that is missing or does not parse.
//
// Error returns a message that names the key but not the raw value or the parse
// error, so it can go to the client as-is. Unwrap returns the parse error, or
// nil when the value was missing.
type ParamError struct {
	Key string
	Msg string
	Err error
}

func (e *ParamError) Error() string {
	return "invalid path parameter " + strconv.Quote(e.Key) + ": " + e.Msg
}

func (e *ParamError) Unwrap() error {
	return e.Err
}

// Path returns the path parameter key from r.PathValue. It returns a
// *ParamError when the value is empty.
//
// r.PathValue is filled by http.ServeMux patterns and by routers that call
// r.SetPathValue, such as chi v5.2.3 and later. Path cannot tell an empty value
// from a key the route does not have, so a misspelled key, or a router that
// does not set path values, also gives a *ParamError on every request. An
// empty match for a "{name...}" wildcard is rejected the same way; read
// r.PathValue directly to accept it.
func Path(r *http.Request, key string) (string, error) {
	v := r.PathValue(key)
	if v == "" {
		return "", &ParamError{Key: key, Msg: "no value provided"}
	}
	return v, nil
}

// PathAs returns the path parameter key converted by parse. It returns a
// *ParamError when the value is empty or parse fails; in the second case the
// parse error is the ParamError's Unwrap value.
//
// Use it to plug in parsers from other packages, for example
//
//	id, err := extract.PathAs(r, "id", uuid.Parse)
func PathAs[T any](r *http.Request, key string, parse func(string) (T, error)) (T, error) {
	var zero T

	v, err := Path(r, key)
	if err != nil {
		return zero, err
	}

	parsed, err := parse(v)
	if err != nil {
		return zero, &ParamError{Key: key, Msg: "invalid value", Err: err}
	}

	return parsed, nil
}

// PathInt returns the path parameter key parsed as a base 10 int. See PathAs
// for the errors it returns.
func PathInt(r *http.Request, key string) (int, error) {
	return PathAs(r, key, strconv.Atoi)
}
