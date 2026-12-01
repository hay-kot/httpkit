package extract

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type composeBody struct {
	Name string `json:"name"`
}

type composeQuery struct {
	Take int `query:"take"`
}

var errComposeInvalid = errors.New("invalid")

func (b composeBody) Validate() error {
	if b.Name == "bad" {
		return errComposeInvalid
	}
	return nil
}

func (q composeQuery) Validate() error {
	if q.Take > 100 {
		return errComposeInvalid
	}
	return nil
}

func serveRequest(t *testing.T, pattern string, req *http.Request, fn func(r *http.Request)) {
	t.Helper()

	called := false
	mux := http.NewServeMux()
	mux.HandleFunc(pattern, func(_ http.ResponseWriter, r *http.Request) {
		called = true
		fn(r)
	})
	mux.ServeHTTP(httptest.NewRecorder(), req)

	if !called {
		t.Fatalf("pattern %q did not match %s", pattern, req.URL)
	}
}

func TestPathBody(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		target   string
		body     string
		wantID   int
		wantBody composeBody
		check    func(t *testing.T, err error)
	}{
		{
			name: "good path and body", key: "id", target: "/items/7", body: `{"name":"soup"}`,
			wantID: 7, wantBody: composeBody{Name: "soup"},
		},
		{name: "bad path, good body", key: "id", target: "/items/x", body: `{"name":"soup"}`, check: wantParamError},
		{name: "bad path wins over bad body", key: "id", target: "/items/x", body: `{`, check: wantParamError},
		{name: "good path, bad body", key: "id", target: "/items/7", body: `{`, check: wantBodyError},
		{name: "good path, invalid body", key: "id", target: "/items/7", body: `{"name":"bad"}`, check: wantInvalid},
		{name: "unknown path key", key: "slug", target: "/items/7", body: `{"name":"soup"}`, check: wantUnknownKey},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			serveRequest(t, "POST /items/{id}", req, func(r *http.Request) {
				id, body, err := PathBody[int, composeBody](r, tc.key, strconv.Atoi)
				if tc.check != nil {
					tc.check(t, err)
					if id != 0 || body != (composeBody{}) {
						t.Errorf("got %d %+v, want zero values on error", id, body)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if id != tc.wantID || body != tc.wantBody {
					t.Errorf("got %d %+v, want %d %+v", id, body, tc.wantID, tc.wantBody)
				}
			})
		})
	}
}

func TestPathQuery(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		target    string
		wantID    int
		wantQuery composeQuery
		check     func(t *testing.T, err error)
	}{
		{name: "good path and query", key: "id", target: "/items/7?take=5", wantID: 7, wantQuery: composeQuery{Take: 5}},
		{name: "bad path, good query", key: "id", target: "/items/x?take=5", check: wantParamError},
		{name: "bad path wins over bad query", key: "id", target: "/items/x?take=y", check: wantParamError},
		{name: "good path, bad query", key: "id", target: "/items/7?take=y", check: wantQueryError},
		{name: "good path, invalid query", key: "id", target: "/items/7?take=500", check: wantInvalid},
		{name: "unknown path key", key: "slug", target: "/items/7?take=5", check: wantUnknownKey},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			serveRequest(t, "GET /items/{id}", req, func(r *http.Request) {
				id, q, err := PathQuery[int, composeQuery](r, tc.key, strconv.Atoi)
				if tc.check != nil {
					tc.check(t, err)
					if id != 0 || q != (composeQuery{}) {
						t.Errorf("got %d %+v, want zero values on error", id, q)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if id != tc.wantID || q != tc.wantQuery {
					t.Errorf("got %d %+v, want %d %+v", id, q, tc.wantID, tc.wantQuery)
				}
			})
		})
	}
}

func wantParamError(t *testing.T, err error) {
	t.Helper()
	var pe *ParamError
	if !errors.As(err, &pe) || pe.Key != "id" {
		t.Errorf("got %v, want *ParamError for id", err)
	}
}

func wantBodyError(t *testing.T, err error) {
	t.Helper()
	var be *BodyError
	if !errors.As(err, &be) {
		t.Errorf("got %v, want *BodyError", err)
	}
}

func wantQueryError(t *testing.T, err error) {
	t.Helper()
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Key != "take" {
		t.Errorf("got %v, want *QueryError for take", err)
	}
}

func wantInvalid(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, errComposeInvalid) {
		t.Errorf("got %v, want the validation error", err)
	}
}

func wantUnknownKey(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrUnknownPathKey) {
		t.Errorf("got %v, want ErrUnknownPathKey", err)
	}
}
