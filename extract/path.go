package extract

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// ErrUnknownPathKey means the matched route has no path parameter with the
// key, which is a bug in the handler or route, not in the request.
var ErrUnknownPathKey = errors.New("extract: route has no such path parameter")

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

// Path returns r.PathValue(key), or a *ParamError when it is empty. When the
// router sets r.Pattern, as http.ServeMux and chi do, a key that the pattern
// does not have gives an error that wraps ErrUnknownPathKey instead.
func Path(r *http.Request, key string) (string, error) {
	v := r.PathValue(key)
	if v == "" {
		if r.Pattern != "" && !patternHasKey(r.Pattern, key) {
			return "", fmt.Errorf("%w: %q in %q", ErrUnknownPathKey, key, r.Pattern)
		}
		return "", &ParamError{Key: key, Msg: "no value provided"}
	}
	return v, nil
}

// patternHasKey reports whether pattern has a wildcard named key. It reads the
// http.ServeMux forms {key} and {key...}, and the chi forms {key:regexp} and
// the * catch-all.
func patternHasKey(pattern, key string) bool {
	if key == "*" {
		return strings.Contains(pattern, "*")
	}

	for {
		start := strings.IndexByte(pattern, '{')
		if start < 0 {
			return false
		}
		pattern = pattern[start+1:]

		end := strings.IndexByte(pattern, '}')
		if end < 0 {
			return false
		}
		name := pattern[:end]
		pattern = pattern[end+1:]

		name, _, _ = strings.Cut(name, ":")
		name = strings.TrimSuffix(name, "...")
		if name == key {
			return true
		}
	}
}

// PathAs returns the path parameter key converted by parse. It returns the
// error from Path, or a *ParamError when parse fails.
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

// PathBody reads the path parameter key with PathAs, then the JSON body with
// Body. The path is read first, so a bad path value wins over a bad body. On
// an error, both results are zero.
//
//	id, req, err := extract.PathBody[uuid.UUID, updateRecipe](r, "id", uuid.Parse)
func PathBody[K, T any](r *http.Request, key string, parse func(string) (K, error)) (K, T, error) {
	return pathThen(r, key, parse, Body[T])
}

// PathQuery is PathBody, but it reads the query string with Query.
func PathQuery[K, T any](r *http.Request, key string, parse func(string) (K, error)) (K, T, error) {
	return pathThen(r, key, parse, Query[T])
}

func pathThen[K, T any](r *http.Request, key string, parse func(string) (K, error), read func(*http.Request) (T, error)) (K, T, error) {
	var (
		zeroK K
		zeroT T
	)

	k, err := PathAs(r, key, parse)
	if err != nil {
		return zeroK, zeroT, err
	}

	v, err := read(r)
	if err != nil {
		return zeroK, zeroT, err
	}

	return k, v, nil
}
