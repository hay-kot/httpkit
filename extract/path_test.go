package extract

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

// serve routes target through a ServeMux registered on pattern, so path values
// are set the same way a real server sets them.
func serve(t *testing.T, pattern, target string, fn func(r *http.Request)) {
	t.Helper()

	called := false
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, func(_ http.ResponseWriter, r *http.Request) {
		called = true
		fn(r)
	})
	mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))

	if !called {
		t.Fatalf("pattern %q did not match %q", pattern, target)
	}
}

func TestPath(t *testing.T) {
	serve(t, "GET /items/{slug}", "/items/hello-world", func(r *http.Request) {
		got, err := Path(r, "slug")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "hello-world" {
			t.Errorf("got %q, want %q", got, "hello-world")
		}
	})
}

func TestPath_Missing(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)

	_, err := Path(r, "slug")

	var pe *ParamError
	if !errors.As(err, &pe) {
		t.Fatalf("got %T, want *ParamError", err)
	}
	if pe.Key != "slug" || pe.Err != nil {
		t.Errorf("got %+v, want key slug and no cause", pe)
	}
	if want := `invalid path parameter "slug": no value provided`; err.Error() != want {
		t.Errorf("got %q, want %q", err.Error(), want)
	}
}

func TestPath_UnknownKey(t *testing.T) {
	serve(t, "GET /items/{id}", "/items/7", func(r *http.Request) {
		_, err := Path(r, "slug")
		if !errors.Is(err, ErrUnknownPathKey) {
			t.Fatalf("got %v, want ErrUnknownPathKey", err)
		}
		var pe *ParamError
		if errors.As(err, &pe) {
			t.Errorf("got a *ParamError, which maps to 400; a route bug must not")
		}
	})
}

func TestPath_EmptyWildcardIsParamError(t *testing.T) {
	serve(t, "GET /files/{rest...}", "/files/", func(r *http.Request) {
		_, err := Path(r, "rest")
		var pe *ParamError
		if !errors.As(err, &pe) || errors.Is(err, ErrUnknownPathKey) {
			t.Errorf("got %v, want a *ParamError for an empty match", err)
		}
	})
}

func TestPatternHasKey(t *testing.T) {
	tests := []struct {
		pattern string
		key     string
		want    bool
	}{
		{"GET /items/{id}", "id", true},
		{"GET /items/{id}/tags/{tag}", "tag", true},
		{"GET example.com/files/{rest...}", "rest", true},
		{"/items/{id:[0-9]+}", "id", true},
		{"/files/*", "*", true},
		{"GET /items/{$}", "id", false},
		{"GET /items/{identifier}", "id", false},
		{"GET /items/{id", "id", false},
		{"/items/*", "id", false},
	}

	for _, tc := range tests {
		if got := patternHasKey(tc.pattern, tc.key); got != tc.want {
			t.Errorf("patternHasKey(%q, %q) = %v, want %v", tc.pattern, tc.key, got, tc.want)
		}
	}
}

func TestPathInt(t *testing.T) {
	tests := []struct {
		name    string
		target  string
		want    int
		wantErr bool
	}{
		{name: "valid", target: "/items/42", want: 42},
		{name: "negative", target: "/items/-7", want: -7},
		{name: "not a number", target: "/items/abc", wantErr: true},
		{name: "float", target: "/items/1.5", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			serve(t, "GET /items/{id}", tc.target, func(r *http.Request) {
				got, err := PathInt(r, "id")
				if tc.wantErr {
					var pe *ParamError
					if !errors.As(err, &pe) {
						t.Fatalf("got %v, want *ParamError", err)
					}
					var numErr *strconv.NumError
					if !errors.As(err, &numErr) {
						t.Errorf("cause %v is not reachable with errors.As", pe.Err)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got != tc.want {
					t.Errorf("got %d, want %d", got, tc.want)
				}
			})
		})
	}
}

func TestPathAs_ErrorHidesCause(t *testing.T) {
	cause := errors.New("secret detail")
	parse := func(string) (string, error) { return "", cause }

	serve(t, "GET /items/{id}", "/items/x", func(r *http.Request) {
		_, err := PathAs(r, "id", parse)
		if !errors.Is(err, cause) {
			t.Fatalf("got %v, want it to wrap the parse error", err)
		}
		if want := `invalid path parameter "id": invalid value`; err.Error() != want {
			t.Errorf("got %q, want %q", err.Error(), want)
		}
	})
}

func TestPathAs_MissingSkipsParse(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	parse := func(string) (int, error) {
		t.Fatal("parse must not run for a missing value")
		return 0, nil
	}

	if _, err := PathAs(r, "id", parse); err == nil {
		t.Fatal("expected an error")
	}
}
