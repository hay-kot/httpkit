package server

import (
	"context"
	"crypto/rand"
	"net/http"
)

type RequestIDFunc func(ctx context.Context) string

var requestIDFunc RequestIDFunc = RequestIDFrom

// SetRequestIDFunc sets the function used to get the request ID from a context.
func SetRequestIDFunc(fn RequestIDFunc) {
	requestIDFunc = fn
}

type requestIDKey struct{}

// RequestIDFrom returns the request ID that MwRequestID stored in ctx, or ""
// when the middleware did not run.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// DefaultRequestIDHeader is the header MwRequestID reads and writes by default.
const DefaultRequestIDHeader = "X-Request-ID"

// maxRequestIDLen limits how much client input ends up in logs and responses.
const maxRequestIDLen = 128

type requestIDOpts struct {
	header   string
	generate func() string
}

type RequestIDOptFunc func(*requestIDOpts)

// WithRequestIDHeader sets the header MwRequestID reads and writes. An empty
// name keeps DefaultRequestIDHeader.
func WithRequestIDHeader(name string) RequestIDOptFunc {
	return func(o *requestIDOpts) {
		if name != "" {
			o.header = name
		}
	}
}

// WithRequestIDGenerator sets the function that makes a new ID, which must be
// safe in a header and in logs. The default is crypto/rand.Text. A nil fn
// keeps the default.
func WithRequestIDGenerator(fn func() string) RequestIDOptFunc {
	return func(o *requestIDOpts) {
		if fn != nil {
			o.generate = fn
		}
	}
}

// MwRequestID gives every request an ID in its context and response header.
// It keeps a client-sent ID of 1 to 128 printable ASCII characters, so strip
// the header at the proxy if clients must not choose it.
func MwRequestID(opts ...RequestIDOptFunc) func(http.Handler) http.Handler {
	o := requestIDOpts{
		header:   DefaultRequestIDHeader,
		generate: rand.Text,
	}
	for _, opt := range opts {
		opt(&o)
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.Header.Get(o.header)
			if !validRequestID(id) {
				id = o.generate()
			}

			w.Header().Set(o.header, id)
			ctx := context.WithValue(r.Context(), requestIDKey{}, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}

	for i := 0; i < len(id); i++ {
		if id[i] < '!' || id[i] > '~' {
			return false
		}
	}

	return true
}
