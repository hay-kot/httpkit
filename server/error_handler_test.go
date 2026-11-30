package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/hay-kot/httpkit/errchain"
	"github.com/hay-kot/httpkit/extract"
)

type logged struct {
	err    error
	status int
	level  slog.Level
	attrs  map[string]slog.Value
	calls  int
}

func (l *logged) Enabled(context.Context, slog.Level) bool { return true }

func (l *logged) Handle(_ context.Context, r slog.Record) error {
	l.calls++
	l.level = r.Level
	l.attrs = map[string]slog.Value{}
	r.Attrs(func(a slog.Attr) bool {
		l.attrs[a.Key] = a.Value
		return true
	})
	l.err, _ = l.attrs["error"].Any().(error)
	l.status = int(l.attrs["status"].Int64())
	return nil
}

func (l *logged) WithAttrs([]slog.Attr) slog.Handler { return l }

func (l *logged) WithGroup(string) slog.Handler { return l }

func runErrorHandler(t *testing.T, opts []ErrorHandlerOptFunc, h errchain.HandlerFunc) (*httptest.ResponseRecorder, *logged) {
	t.Helper()

	got := &logged{}
	opts = append([]ErrorHandlerOptFunc{WithErrorLogger(got)}, opts...)

	rec := httptest.NewRecorder()
	ErrorHandler(opts...)(h).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	return rec, got
}

func decodeErrorResp(t *testing.T, rec *httptest.ResponseRecorder) ErrorResp {
	t.Helper()

	var body ErrorResp
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body %q is not an ErrorResp: %v", rec.Body.String(), err)
	}
	return body
}

func TestErrorHandler_BuiltInRules(t *testing.T) {
	unsetRequestIDFunc()

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
		wantData   any
	}{
		{
			name:       "max bytes",
			err:        fmt.Errorf("decode: %w", &http.MaxBytesError{Limit: 10}),
			wantStatus: http.StatusRequestEntityTooLarge,
			wantMsg:    "request body too large",
		},
		{
			name:       "field errors",
			err:        extract.FieldErrors{{Field: "name", Message: "is required"}, {Field: "count", Message: "must be a number"}},
			wantStatus: http.StatusUnprocessableEntity,
			wantMsg:    "invalid request",
			wantData:   map[string]any{"name": "is required", "count": "must be a number"},
		},
		{
			name:       "param error",
			err:        &extract.ParamError{Key: "id", Msg: "invalid value", Err: errors.New("secret")},
			wantStatus: http.StatusBadRequest,
			wantMsg:    `invalid path parameter "id": invalid value`,
		},
		{
			name:       "body error",
			err:        &extract.BodyError{Err: errors.New("unexpected EOF")},
			wantStatus: http.StatusBadRequest,
			wantMsg:    "invalid request body",
		},
		{
			name:       "no body",
			err:        fmt.Errorf("create item: %w", extract.ErrNoBody),
			wantStatus: http.StatusBadRequest,
			wantMsg:    "request body is empty",
		},
		{
			name:       "unknown error is opaque",
			err:        errors.New("pq: connection refused at 10.0.0.1"),
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "internal server error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, log := runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
				return tc.err
			})

			if rec.Code != tc.wantStatus {
				t.Errorf("status: got %d, want %d", rec.Code, tc.wantStatus)
			}

			body := decodeErrorResp(t, rec)
			if body.Message != tc.wantMsg || body.StatusCode != tc.wantStatus {
				t.Errorf("body: got %+v, want message %q and statusCode %d", body, tc.wantMsg, tc.wantStatus)
			}
			if !reflect.DeepEqual(body.Data, tc.wantData) {
				t.Errorf("data: got %#v, want %#v", body.Data, tc.wantData)
			}

			if log.calls != 1 || log.err == nil || log.err.Error() != tc.err.Error() || log.status != tc.wantStatus {
				t.Errorf("log: got %d calls, err %v, status %d", log.calls, log.err, log.status)
			}
		})
	}
}

var errConflict = errors.New("already exists")

func TestErrorHandler_Mappers(t *testing.T) {
	unsetRequestIDFunc()

	skip := func(error) (*ErrorBuilder, bool) { return nil, false }
	conflict := func(err error) (*ErrorBuilder, bool) {
		if !errors.Is(err, errConflict) {
			return nil, false
		}
		return Err(err).Status(http.StatusConflict).Msg("item already exists"), true
	}
	never := func(error) (*ErrorBuilder, bool) {
		t.Error("a mapper after the first match must not run")
		return nil, false
	}
	opts := []ErrorHandlerOptFunc{WithErrorMappers(skip, conflict, never)}

	rec, log := runErrorHandler(t, opts, func(http.ResponseWriter, *http.Request) error {
		return fmt.Errorf("create: %w", errConflict)
	})

	if rec.Code != http.StatusConflict {
		t.Errorf("status: got %d, want %d", rec.Code, http.StatusConflict)
	}
	if body := decodeErrorResp(t, rec); body.Message != "item already exists" {
		t.Errorf("message: got %q", body.Message)
	}
	if log.status != http.StatusConflict {
		t.Errorf("log status: got %d", log.status)
	}
}

func TestErrorHandler_BuiltInsRunBeforeMappers(t *testing.T) {
	unsetRequestIDFunc()

	all := func(error) (*ErrorBuilder, bool) {
		return Error().Status(http.StatusTeapot), true
	}

	rec, _ := runErrorHandler(t, []ErrorHandlerOptFunc{WithErrorMappers(all)}, func(http.ResponseWriter, *http.Request) error {
		return extract.ErrNoBody
	})

	if rec.Code != http.StatusBadRequest {
		t.Errorf("status: got %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestErrorHandler_AlreadyWritten(t *testing.T) {
	unsetRequestIDFunc()

	cause := errors.New("cause")
	rec, log := runErrorHandler(t, nil, func(w http.ResponseWriter, r *http.Request) error {
		return Err(cause).Status(http.StatusForbidden).Msg("nope").Write(r.Context(), w)
	})

	if rec.Code != http.StatusForbidden {
		t.Errorf("status: got %d, want %d", rec.Code, http.StatusForbidden)
	}
	if n := strings.Count(rec.Body.String(), "statusCode"); n != 1 {
		t.Errorf("want exactly one response body, got %d in %q", n, rec.Body.String())
	}
	if !errors.Is(log.err, cause) || log.status != http.StatusForbidden {
		t.Errorf("log: got err %v, status %d", log.err, log.status)
	}
}

func TestErrorHandler_Success(t *testing.T) {
	rec, log := runErrorHandler(t, nil, func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 || log.calls != 0 {
		t.Errorf("got status %d, body %q, %d log calls", rec.Code, rec.Body.String(), log.calls)
	}
}

func TestErrorHandler_RequestID(t *testing.T) {
	t.Cleanup(unsetRequestIDFunc)
	SetRequestIDFunc(func(context.Context) string { return "req-1" })

	rec, _ := runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	})

	if body := decodeErrorResp(t, rec); body.RequestID != "req-1" {
		t.Errorf("requestId: got %q, want %q", body.RequestID, "req-1")
	}
}

type failingWriter struct {
	*httptest.ResponseRecorder
}

var errWrite = errors.New("connection reset")

func (f failingWriter) Write([]byte) (int, error) {
	return 0, errWrite
}

func TestErrorHandler_WriteFailure(t *testing.T) {
	unsetRequestIDFunc()

	cause := errors.New("boom")
	log := &logged{}
	h := ErrorHandler(WithErrorLogger(log))(errchain.HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		return cause
	}))

	h.ServeHTTP(failingWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, "/", nil))

	if !errors.Is(log.err, cause) || !errors.Is(log.err, errWrite) {
		t.Errorf("log err %v must wrap the handler error and the write error", log.err)
	}
}

func TestErrorHandler_NoLogger(t *testing.T) {
	rec := httptest.NewRecorder()
	h := ErrorHandler()(errchain.HandlerFunc(func(http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	}))

	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status: got %d", rec.Code)
	}
}

func TestErrorHandler_PartialResponse(t *testing.T) {
	unsetRequestIDFunc()

	cause := errors.New("stream broke")
	rec, log := runErrorHandler(t, nil, func(w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		return cause
	})

	if rec.Code != http.StatusOK || rec.Body.String() != "partial" {
		t.Errorf("got %d %q, want the handler's response untouched", rec.Code, rec.Body.String())
	}
	if !errors.Is(log.err, cause) || log.status != http.StatusOK {
		t.Errorf("log: got err %v, status %d, want the cause and 200", log.err, log.status)
	}
}

func TestErrorHandler_MarshalFailure(t *testing.T) {
	unsetRequestIDFunc()

	bad := func(err error) (*ErrorBuilder, bool) {
		return Err(err).Status(http.StatusConflict).Msg("conflict").Data(map[string]any{"f": func() {}}), true
	}

	rec, log := runErrorHandler(t, []ErrorHandlerOptFunc{WithErrorMappers(bad)}, func(http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	})

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status: got %d, want 500", rec.Code)
	}
	if body := decodeErrorResp(t, rec); body.Message != "internal server error" {
		t.Errorf("fallback body: got %+v", body)
	}
	var jsonErr *json.UnsupportedTypeError
	if !errors.As(log.err, &jsonErr) || log.status != http.StatusInternalServerError {
		t.Errorf("log: got err %v, status %d", log.err, log.status)
	}
}

func TestErrorHandler_InvalidMapperStatus(t *testing.T) {
	unsetRequestIDFunc()

	for _, status := range []int{0, http.StatusEarlyHints, 1000} {
		mapper := func(err error) (*ErrorBuilder, bool) {
			return Err(err).Status(status).Msg("bad"), true
		}

		rec, _ := runErrorHandler(t, []ErrorHandlerOptFunc{WithErrorMappers(mapper)}, func(http.ResponseWriter, *http.Request) error {
			return errors.New("boom")
		})

		if rec.Code != http.StatusInternalServerError {
			t.Errorf("mapper status %d: got %d, want 500", status, rec.Code)
		}
	}
}

func TestErrorHandler_NilBuilderMapperSkipped(t *testing.T) {
	unsetRequestIDFunc()

	nilBuilder := func(error) (*ErrorBuilder, bool) { return nil, true }
	teapot := func(err error) (*ErrorBuilder, bool) {
		return Err(err).Status(http.StatusTeapot).Msg("teapot"), true
	}

	rec, _ := runErrorHandler(t, []ErrorHandlerOptFunc{WithErrorMappers(nilBuilder, teapot)}, func(http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	})

	if rec.Code != http.StatusTeapot {
		t.Errorf("status: got %d, want 418", rec.Code)
	}
}

func TestErrorHandler_FieldErrorsVariants(t *testing.T) {
	unsetRequestIDFunc()

	dup := extract.FieldErrors{{Field: "name", Message: "is required"}, {Field: "name", Message: "must be short"}}

	tests := []struct {
		name string
		err  error
	}{
		{name: "value", err: dup},
		{name: "pointer", err: &dup},
		{name: "wrapped pointer", err: fmt.Errorf("validate: %w", &dup)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
				return tc.err
			})

			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status: got %d, want 422", rec.Code)
			}
			want := map[string]any{"name": "is required; must be short"}
			if body := decodeErrorResp(t, rec); !reflect.DeepEqual(body.Data, want) {
				t.Errorf("data: got %#v, want %#v", body.Data, want)
			}
		})
	}
}

func TestErrorHandler_LogRecord(t *testing.T) {
	SetRequestIDFunc(func(context.Context) string { return "req-1" })
	t.Cleanup(unsetRequestIDFunc)

	_, log := runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
		return errors.New("boom")
	})
	if log.level != slog.LevelError {
		t.Errorf("5xx level: got %v, want ERROR", log.level)
	}
	for key, want := range map[string]string{"method": "GET", "path": "/", "request_id": "req-1"} {
		if got := log.attrs[key].String(); got != want {
			t.Errorf("attr %s: got %q, want %q", key, got, want)
		}
	}

	_, log = runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
		return extract.ErrNoBody
	})
	if log.level != slog.LevelInfo {
		t.Errorf("4xx level: got %v, want INFO", log.level)
	}
}

func TestErrorHandler_JoinedErrors(t *testing.T) {
	unsetRequestIDFunc()

	rec, _ := runErrorHandler(t, nil, func(http.ResponseWriter, *http.Request) error {
		return fmt.Errorf("wrap: %w", errors.Join(errors.New("other"), extract.FieldErrors{{Field: "a", Message: "bad"}}))
	})

	if rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("status: got %d, want 422 from the FieldErrors inside errors.Join", rec.Code)
	}
}

func TestErrorHandler_WithoutBuiltinRules(t *testing.T) {
	unsetRequestIDFunc()

	var seen error
	typeErrors := func(err error) (*ErrorBuilder, bool) {
		seen = err
		return Err(err).Status(http.StatusUnprocessableEntity).Msg("mapped"), true
	}

	rec, _ := runErrorHandler(t, []ErrorHandlerOptFunc{WithoutBuiltinRules(), WithErrorMappers(typeErrors)}, func(http.ResponseWriter, *http.Request) error {
		return &extract.BodyError{Err: errors.New("json: cannot unmarshal")}
	})
	if rec.Code != http.StatusUnprocessableEntity || seen == nil {
		t.Errorf("got %d, want the mapper to handle the BodyError", rec.Code)
	}

	rec, _ = runErrorHandler(t, []ErrorHandlerOptFunc{WithoutBuiltinRules()}, func(http.ResponseWriter, *http.Request) error {
		return extract.ErrNoBody
	})
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("got %d, want 500 with no rule for ErrNoBody", rec.Code)
	}
}
