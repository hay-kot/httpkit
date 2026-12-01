package server

import (
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hay-kot/httpkit/errchain"
	"github.com/hay-kot/httpkit/extract"
)

type testID [16]byte

func (id *testID) UnmarshalText(b []byte) error {
	if len(b) != 32 {
		return errors.New("bad id")
	}
	_, err := hex.Decode(id[:], b)
	return err
}

type recipeQuery struct {
	ID   testID `query:"id"`
	Take uint8  `query:"take"`
}

type recipeBody struct {
	Servings int       `json:"servings"`
	Name     string    `json:"name"`
	Tags     []string  `json:"tags"`
	Small    uint8     `json:"small"`
	ID       testID    `json:"id"`
	Reader   io.Reader `json:"reader"`
	Nested   struct {
		On bool `json:"on"`
	} `json:"nested"`
}

func serveRequestError(t *testing.T, mapper ErrorMapper, req *http.Request) (int, ErrorResp) {
	t.Helper()

	h := ErrorHandler(WithErrorMappers(mapper))(errchain.HandlerFunc(func(w http.ResponseWriter, r *http.Request) error {
		if r.Method == http.MethodGet {
			_, err := extract.Query[recipeQuery](r)
			return err
		}
		_, err := extract.Body[recipeBody](r)
		return err
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, decodeErrorResp(t, rec)
}

func getQuery(q string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/?"+q, nil)
}

func postBody(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
}

func TestRequestErrorMapper_FieldErrors(t *testing.T) {
	unsetRequestIDFunc()

	tests := []struct {
		name     string
		req      *http.Request
		wantData map[string]any
	}{
		{"query text unmarshaler", getQuery("id=bad"), map[string]any{"id": "invalid value"}},
		{"query out of range", getQuery("take=300"), map[string]any{"take": "out of range"}},
		{"body number", postBody(`{"servings":"two"}`), map[string]any{"servings": "must be a number"}},
		{"body string", postBody(`{"name":5}`), map[string]any{"name": "must be a string"}},
		{"body array", postBody(`{"tags":"a"}`), map[string]any{"tags": "must be an array"}},
		{"body overflow", postBody(`{"small":300}`), map[string]any{"small": "invalid number"}},
		{"body fraction into int", postBody(`{"servings":1.5}`), map[string]any{"servings": "invalid number"}},
		{"body text unmarshaler array kind", postBody(`{"id":5}`), map[string]any{"id": "must be a string"}},
		{"body interface", postBody(`{"reader":{}}`), map[string]any{"reader": "invalid value"}},
		{"body nested path", postBody(`{"nested":{"on":"yes"}}`), map[string]any{"nested.on": "must be a boolean"}},
		{"body object", postBody(`{"nested":[]}`), map[string]any{"nested": "must be an object"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serveRequestError(t, RequestErrorMapper, tc.req)
			if status != http.StatusUnprocessableEntity || body.StatusCode != http.StatusUnprocessableEntity {
				t.Errorf("status: got %d (body %d), want 422", status, body.StatusCode)
			}
			if body.Message != "invalid request" {
				t.Errorf("message: got %q, want %q", body.Message, "invalid request")
			}
			if !reflect.DeepEqual(body.Data, tc.wantData) {
				t.Errorf("data: got %#v, want %#v", body.Data, tc.wantData)
			}
		})
	}
}

func TestRequestErrorMapper_MalformedStays400(t *testing.T) {
	unsetRequestIDFunc()

	tests := []struct {
		name    string
		req     *http.Request
		wantMsg string
	}{
		{"syntax", postBody(`{"servings":`), "invalid request body"},
		{"data after value", postBody(`{} {}`), "invalid request body"},
		{"type error without field", postBody(`[1]`), "invalid request body"},
		{"no body", postBody(""), "request body is empty"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, body := serveRequestError(t, RequestErrorMapper, tc.req)
			if status != http.StatusBadRequest || body.Message != tc.wantMsg || body.Data != nil {
				t.Errorf("got %d %+v, want 400 %q without data", status, body, tc.wantMsg)
			}
		})
	}
}

func TestNewRequestErrorMapper_FieldErrorStatus(t *testing.T) {
	unsetRequestIDFunc()

	mapper := NewRequestErrorMapper(WithFieldErrorStatus(http.StatusBadRequest))

	for _, req := range []*http.Request{getQuery("id=bad"), postBody(`{"servings":"two"}`)} {
		status, body := serveRequestError(t, mapper, req)
		if status != http.StatusBadRequest || body.StatusCode != http.StatusBadRequest {
			t.Errorf("%s %s: got %d, want 400", req.Method, req.URL, status)
		}
		if body.Message != "invalid request" || body.Data == nil {
			t.Errorf("%s %s: got %+v, want the field data", req.Method, req.URL, body)
		}
	}
}
