package errchain

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func recordingMiddleware(name string, calls *[]string) Middleware {
	return func(next Handler) Handler {
		return HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
			*calls = append(*calls, name)
			return next.ServeHTTP(w, r)
		})
	}
}

func TestChain(t *testing.T) {
	var calls []string
	mw := func(name string) Middleware { return recordingMiddleware(name, &calls) }

	inner := Chain(mw("b"), nil, mw("c"))
	outer := Chain(mw("a"), inner, mw("d"))

	h := outer(HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		calls = append(calls, "handler")
		return nil
	}))

	if err := h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{"a", "b", "c", "d", "handler"}
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("got %v, want %v", calls, want)
	}
}

func TestChain_Empty(t *testing.T) {
	called := false
	h := Chain()(HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		called = true
		return nil
	}))

	if err := h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !called {
		t.Error("an empty Chain must call the handler")
	}
}

func TestChain_CopiesInput(t *testing.T) {
	var calls []string
	mw := func(name string) Middleware { return recordingMiddleware(name, &calls) }

	base := make([]Middleware, 0, 4)
	base = append(base, mw("auth"))
	admin := Chain(append(base, mw("admin"))...)
	_ = Chain(append(base, mw("user"))...)

	h := admin(HandlerFunc(func(http.ResponseWriter, *http.Request) error { return nil }))
	if err := h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if want := []string{"auth", "admin"}; !reflect.DeepEqual(calls, want) {
		t.Errorf("got %v, want %v", calls, want)
	}
}
