package extract

import (
	"net/http"
	"strconv"
)

// ParamError is a path parameter that is missing or does not parse. Unwrap
// returns the parse error.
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

// Path returns r.PathValue(key), or a *ParamError when it is empty. A key
// that the route does not have is also empty.
func Path(r *http.Request, key string) (string, error) {
	v := r.PathValue(key)
	if v == "" {
		return "", &ParamError{Key: key, Msg: "no value provided"}
	}
	return v, nil
}

// PathAs returns the path parameter key converted by parse, or a *ParamError
// when it is empty or parse fails.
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

// PathInt is PathAs with strconv.Atoi.
func PathInt(r *http.Request, key string) (int, error) {
	return PathAs(r, key, strconv.Atoi)
}
