package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

type RequestIDFunc func(ctx context.Context) string

var requestIDFunc RequestIDFunc = RequestIDFrom

// SetRequestIDFunc sets the function used to get the request ID from a context.
// The default is RequestIDFrom, which returns the ID the RequestID middleware
// stored. Set it to use another source, such as an OpenTelemetry trace ID.
func SetRequestIDFunc(fn RequestIDFunc) {
	requestIDFunc = fn
}

type requestIDKey struct{}

// RequestIDFrom returns the request ID that the RequestID middleware stored in
// ctx, or "" when the middleware did not run.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// DefaultRequestIDHeader is the header RequestID reads and writes by default.
const DefaultRequestIDHeader = "X-Request-ID"

// maxRequestIDLen limits how much client input ends up in logs and responses.
const maxRequestIDLen = 128

type requestIDOpts struct {
	header   string
	generate func() string
}

type RequestIDOptFunc func(*requestIDOpts)

// WithRequestIDHeader sets the header RequestID reads the incoming ID from and
// writes the ID to. The default is DefaultRequestIDHeader. An empty name keeps
// the default.
func WithRequestIDHeader(name string) RequestIDOptFunc {
	return func(o *requestIDOpts) {
		if name != "" {
			o.header = name
		}
	}
}

// WithRequestIDGenerator sets the function that makes a new ID when the request
// does not carry a usable one. The default makes 32 random hex characters. A
// nil fn keeps the default. The middleware does not check what fn returns, so
// it must return a non-empty value that is safe in a header and in logs.
func WithRequestIDGenerator(fn func() string) RequestIDOptFunc {
	return func(o *requestIDOpts) {
		if fn != nil {
			o.generate = fn
		}
	}
}

// RequestID returns middleware that gives every request an ID. It keeps the ID
// from the request header when one is present and usable (1 to 128 printable
// ASCII characters, no spaces), and otherwise generates one. Clients can thus
// choose their own ID, including one another request used; when only a
// trusted proxy should set it, strip the header from client requests first. The ID is stored
// in the request context, where RequestIDFrom reads it, and set on the response
// header.
//
// ErrorBuilder.Write includes the ID in error responses unless
// SetRequestIDFunc replaced the default lookup.
func RequestID(opts ...RequestIDOptFunc) func(http.Handler) http.Handler {
	o := requestIDOpts{
		header:   DefaultRequestIDHeader,
		generate: newRequestID,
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

var requestIDFallback atomic.Uint64

func newRequestID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		// Before Go 1.24, rand.Read can fail on platforms without a working
		// entropy source; from 1.24 it never returns an error. An ID unique
		// within this process is better than failing the request.
		return strconv.FormatInt(time.Now().UnixNano(), 16) + "-" +
			strconv.FormatUint(requestIDFallback.Add(1), 16)
	}
	return hex.EncodeToString(b)
}
