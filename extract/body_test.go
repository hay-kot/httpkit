package extract

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type item struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func jsonRequest(body string) *http.Request {
	return httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
}

func TestBody(t *testing.T) {
	got, err := Body[item](jsonRequest(`{"name":"apple","count":3}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if want := (item{Name: "apple", Count: 3}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestBody_Errors(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantFields FieldErrors
		wantBody   bool
		wantNoBody bool
	}{
		{name: "empty", body: "", wantNoBody: true},
		{name: "malformed", body: `{"name":`, wantBody: true},
		{name: "wrong top level shape", body: `[1,2]`, wantBody: true},
		{name: "second value", body: `{"name":"a"}{"count":9}`, wantBody: true},
		{name: "trailing garbage", body: `{"name":"a"} x`, wantBody: true},
		{name: "trailing bracket", body: `{"name":"a"}]`, wantBody: true},
		{name: "text for number", body: `{"count":"three"}`, wantBody: true},
		{name: "number for text", body: `{"name":5}`, wantBody: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Body[item](jsonRequest(tc.body))
			assertBodyErr(t, err, tc.wantFields, tc.wantBody, tc.wantNoBody)
		})
	}
}

func TestBody_TypeErrorUnwraps(t *testing.T) {
	_, err := Body[item](jsonRequest(`{"count":"three"}`))

	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) || typeErr.Field != "count" {
		t.Errorf("got %v, want a *json.UnmarshalTypeError for count through Unwrap", err)
	}
}

func TestBody_NilBody(t *testing.T) {
	r := jsonRequest("")
	r.Body = nil

	if _, err := Body[item](r); !errors.Is(err, ErrNoBody) {
		t.Errorf("got %v, want ErrNoBody", err)
	}
}

func TestBody_TrailingWhitespace(t *testing.T) {
	if _, err := Body[item](jsonRequest("{\"name\":\"a\"}\n\t ")); err != nil {
		t.Errorf("trailing whitespace must be accepted, got %v", err)
	}
}

type failingReader struct {
	data string
	err  error
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.data == "" {
		return 0, f.err
	}
	n := copy(p, f.data)
	f.data = f.data[n:]
	return n, nil
}

func TestBody_ReadErrorPassesThrough(t *testing.T) {
	errReset := errors.New("connection reset by peer")

	for _, data := range []string{"", `{"name":`, `{"name":"a"}`} {
		r := jsonRequest("")
		r.Body = io.NopCloser(&failingReader{data: data, err: errReset})

		_, err := Body[item](r)
		if !errors.Is(err, errReset) {
			t.Errorf("data %q: got %T %v, want the read error unchanged", data, err, err)
		}
		var be *BodyError
		if errors.As(err, &be) {
			t.Errorf("data %q: a read failure must not be a *BodyError", data)
		}
	}
}

func TestBody_PointerType(t *testing.T) {
	got, err := Body[*item](jsonRequest(`{"name":"a"}`))
	if err != nil || got == nil || got.Name != "a" {
		t.Fatalf("got %+v, %v", got, err)
	}

	if _, err := Body[*item](jsonRequest(`null`)); !errors.Is(err, ErrNoBody) {
		t.Errorf("null body: got %v, want ErrNoBody", err)
	}

	_, err = Body[*ptrChecked](jsonRequest(`{}`))
	assertBodyErr(t, err, FieldErrors{{Field: "name", Message: "is required"}}, false, false)
}

func TestBody_MaxBytes(t *testing.T) {
	r := jsonRequest(`{"name":"` + strings.Repeat("a", 100) + `"}`)
	r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, 10)

	_, err := Body[item](r)

	var tooLarge *http.MaxBytesError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("got %T %v, want *http.MaxBytesError", err, err)
	}
}

func TestBodyStrict(t *testing.T) {
	_, err := Body[item](jsonRequest(`{"name":"a","extra":1}`))
	if err != nil {
		t.Fatalf("Body must ignore unknown fields, got %v", err)
	}

	_, err = BodyStrict[item](jsonRequest(`{"name":"a","extra":1}`))
	assertBodyErr(t, err, nil, true, false)
}

type selfChecked struct {
	Name string `json:"name"`
}

var errNameRequired = errors.New("name is required")

func (s selfChecked) Validate() error {
	if s.Name == "" {
		return errNameRequired
	}
	return nil
}

type ptrChecked struct {
	Name string `json:"name"`
}

func (p *ptrChecked) Validate() error {
	if p.Name == "" {
		return FieldErrors{{Field: "name", Message: "is required"}}
	}
	return nil
}

func TestBody_Validator(t *testing.T) {
	if _, err := Body[selfChecked](jsonRequest(`{}`)); !errors.Is(err, errNameRequired) {
		t.Errorf("value receiver: got %v, want errNameRequired", err)
	}

	_, err := Body[ptrChecked](jsonRequest(`{}`))
	assertBodyErr(t, err, FieldErrors{{Field: "name", Message: "is required"}}, false, false)

	if _, err := Body[selfChecked](jsonRequest(`{"name":"ok"}`)); err != nil {
		t.Errorf("valid body: unexpected error %v", err)
	}
}

func TestSetValidator(t *testing.T) {
	t.Cleanup(func() { SetValidator(nil) })

	errGlobal := errors.New("global")
	var seen any
	SetValidator(func(v any) error {
		seen = v
		return errGlobal
	})

	_, err := Body[*selfChecked](jsonRequest(`{}`))
	if !errors.Is(err, errGlobal) {
		t.Errorf("got %v, want the SetValidator error before Validate runs", err)
	}
	if _, ok := seen.(*selfChecked); !ok {
		t.Errorf("validator got %T, want *selfChecked", seen)
	}

	SetValidator(func(any) error { return nil })
	if _, err := Body[selfChecked](jsonRequest(`{}`)); !errors.Is(err, errNameRequired) {
		t.Errorf("got %v, want Validate to run after a passing SetValidator func", err)
	}
}

func TestFieldErrors_Error(t *testing.T) {
	fe := FieldErrors{{Field: "a", Message: "is required"}, {Field: "b", Message: "must be text"}}
	if want := "invalid fields: a: is required; b: must be text"; fe.Error() != want {
		t.Errorf("got %q, want %q", fe.Error(), want)
	}
}

func assertBodyErr(t *testing.T, err error, wantFields FieldErrors, wantBody, wantNoBody bool) {
	t.Helper()

	switch {
	case wantNoBody:
		if !errors.Is(err, ErrNoBody) {
			t.Errorf("got %v, want ErrNoBody", err)
		}
	case wantBody:
		var be *BodyError
		if !errors.As(err, &be) {
			t.Fatalf("got %T %v, want *BodyError", err, err)
		}
		if be.Unwrap() == nil {
			t.Error("BodyError must wrap the decoder error")
		}
	default:
		var fe FieldErrors
		if !errors.As(err, &fe) {
			t.Fatalf("got %T %v, want FieldErrors", err, err)
		}
		if !reflect.DeepEqual(fe, wantFields) {
			t.Errorf("got %+v, want %+v", fe, wantFields)
		}
	}
}
