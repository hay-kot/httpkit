package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func runRequestID(t *testing.T, mw func(http.Handler) http.Handler, header, value string) (ctxID, respID string) {
	t.Helper()

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if value != "" {
		r.Header.Set(header, value)
	}

	rec := httptest.NewRecorder()
	mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctxID = RequestIDFrom(r.Context())
	})).ServeHTTP(rec, r)

	return ctxID, rec.Header().Get(header)
}

func TestRequestID_KeepsIncoming(t *testing.T) {
	ctxID, respID := runRequestID(t, MwRequestID(), DefaultRequestIDHeader, "abc-123")

	if ctxID != "abc-123" || respID != "abc-123" {
		t.Errorf("got context %q and response %q, want abc-123 for both", ctxID, respID)
	}
}

func TestRequestID_Generates(t *testing.T) {
	tests := []struct {
		name     string
		incoming string
	}{
		{name: "missing", incoming: ""},
		{name: "too long", incoming: strings.Repeat("a", maxRequestIDLen+1)},
		{name: "space", incoming: "abc 123"},
		{name: "control character", incoming: "abc\x01"},
		{name: "non ascii", incoming: "abcé"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctxID, respID := runRequestID(t, MwRequestID(), DefaultRequestIDHeader, tc.incoming)

			if len(ctxID) != 26 || ctxID == tc.incoming {
				t.Errorf("got %q, want a new 26 character ID", ctxID)
			}
			if respID != ctxID {
				t.Errorf("response header %q does not match context ID %q", respID, ctxID)
			}
		})
	}
}

func TestRequestID_UniqueIDs(t *testing.T) {
	a, _ := runRequestID(t, MwRequestID(), DefaultRequestIDHeader, "")
	b, _ := runRequestID(t, MwRequestID(), DefaultRequestIDHeader, "")

	if a == b {
		t.Errorf("two requests got the same ID %q", a)
	}
}

func TestRequestID_Options(t *testing.T) {
	mw := MwRequestID(
		WithRequestIDHeader("X-Trace"),
		WithRequestIDGenerator(func() string { return "generated" }),
	)

	ctxID, respID := runRequestID(t, mw, "X-Trace", "")
	if ctxID != "generated" || respID != "generated" {
		t.Errorf("got context %q and response %q, want generated", ctxID, respID)
	}

	ctxID, _ = runRequestID(t, mw, "X-Trace", "from-client")
	if ctxID != "from-client" {
		t.Errorf("got %q, want the custom header value", ctxID)
	}
}

func TestRequestID_EmptyOptionsKeepDefaults(t *testing.T) {
	mw := MwRequestID(WithRequestIDHeader(""), WithRequestIDGenerator(nil))

	ctxID, respID := runRequestID(t, mw, DefaultRequestIDHeader, "")
	if len(ctxID) != 26 || respID != ctxID {
		t.Errorf("got context %q and response %q, want a default ID on the default header", ctxID, respID)
	}
}

func TestRequestIDFrom_Empty(t *testing.T) {
	if id := RequestIDFrom(context.Background()); id != "" {
		t.Errorf("got %q, want empty", id)
	}
}

func TestRequestID_InErrorResponse(t *testing.T) {
	t.Cleanup(func() { SetRequestIDFunc(RequestIDFrom) })
	SetRequestIDFunc(RequestIDFrom)

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set(DefaultRequestIDHeader, "req-42")
	rec := httptest.NewRecorder()

	MwRequestID()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = Err(errors.New("boom")).Write(r.Context(), w)
	})).ServeHTTP(rec, r)

	if !strings.Contains(rec.Body.String(), `"requestId":"req-42"`) {
		t.Errorf("body %q does not include the request ID", rec.Body.String())
	}
}
