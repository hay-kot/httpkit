package server

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStatusRecorder(t *testing.T) {
	tests := []struct {
		name        string
		handler     func(w http.ResponseWriter)
		wantStatus  int
		wantBytes   int64
		wantWritten bool
	}{
		{
			name:       "nothing written",
			handler:    func(http.ResponseWriter) {},
			wantStatus: http.StatusOK,
		},
		{
			name:        "explicit status",
			handler:     func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) },
			wantStatus:  http.StatusNotFound,
			wantWritten: true,
		},
		{
			name:        "write without header",
			handler:     func(w http.ResponseWriter) { _, _ = w.Write([]byte("hello")) },
			wantStatus:  http.StatusOK,
			wantBytes:   5,
			wantWritten: true,
		},
		{
			name: "first status wins",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusCreated)
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("ab"))
				_, _ = w.Write([]byte("cd"))
			},
			wantStatus:  http.StatusCreated,
			wantBytes:   4,
			wantWritten: true,
		},
		{
			name:        "switching protocols is final",
			handler:     func(w http.ResponseWriter) { w.WriteHeader(http.StatusSwitchingProtocols) },
			wantStatus:  http.StatusSwitchingProtocols,
			wantWritten: true,
		},
		{
			name:        "flush sends headers",
			handler:     func(w http.ResponseWriter) { w.(http.Flusher).Flush() },
			wantStatus:  http.StatusOK,
			wantWritten: true,
		},
		{
			name: "read from",
			handler: func(w http.ResponseWriter) {
				_, _ = io.Copy(w, strings.NewReader("hello world"))
			},
			wantStatus:  http.StatusOK,
			wantBytes:   11,
			wantWritten: true,
		},
		{
			name: "informational status is not final",
			handler: func(w http.ResponseWriter) {
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusAccepted)
			},
			wantStatus:  http.StatusAccepted,
			wantWritten: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := NewStatusRecorder(httptest.NewRecorder())
			tc.handler(rec)

			if rec.Status() != tc.wantStatus || rec.BytesWritten() != tc.wantBytes || rec.Written() != tc.wantWritten {
				t.Errorf("got status %d, bytes %d, written %v; want %d, %d, %v",
					rec.Status(), rec.BytesWritten(), rec.Written(),
					tc.wantStatus, tc.wantBytes, tc.wantWritten)
			}
		})
	}
}

func TestStatusRecorder_Flush(t *testing.T) {
	inner := httptest.NewRecorder()
	NewStatusRecorder(inner).Flush()

	if !inner.Flushed {
		t.Error("Flush did not reach the wrapped writer")
	}
}

type deadlineWriter struct {
	http.ResponseWriter
	deadline time.Time
}

func (d *deadlineWriter) SetWriteDeadline(t time.Time) error {
	d.deadline = t
	return nil
}

func TestStatusRecorder_ResponseController(t *testing.T) {
	inner := &deadlineWriter{ResponseWriter: httptest.NewRecorder()}
	want := time.Now().Add(time.Minute)

	if err := http.NewResponseController(NewStatusRecorder(inner)).SetWriteDeadline(want); err != nil {
		t.Fatalf("SetWriteDeadline through the recorder: %v", err)
	}
	if !inner.deadline.Equal(want) {
		t.Errorf("deadline did not reach the wrapped writer")
	}
}

// plainWriter supports nothing beyond http.ResponseWriter.
type plainWriter struct {
	header http.Header
	body   strings.Builder
}

func (p *plainWriter) Header() http.Header         { return p.header }
func (p *plainWriter) Write(b []byte) (int, error) { return p.body.Write(b) }
func (p *plainWriter) WriteHeader(int)             {}

func TestStatusRecorder_UnsupportedFeatures(t *testing.T) {
	inner := &plainWriter{header: http.Header{}}
	rec := NewStatusRecorder(inner)

	if err := http.NewResponseController(rec).Flush(); !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("Flush: got %v, want http.ErrNotSupported", err)
	}
	if rec.Written() {
		t.Error("a failed flush must not mark the response written")
	}
	if _, _, err := rec.Hijack(); !errors.Is(err, http.ErrNotSupported) {
		t.Errorf("Hijack: got %v, want http.ErrNotSupported", err)
	}
	if rec.Written() {
		t.Error("a failed hijack must not mark the response written")
	}

	n, err := rec.ReadFrom(strings.NewReader("abc"))
	if err != nil || n != 3 || inner.body.String() != "abc" {
		t.Errorf("ReadFrom without io.ReaderFrom: got n=%d err=%v body=%q", n, err, inner.body.String())
	}
}

type hijackWriter struct {
	http.ResponseWriter
	hijacked bool
}

func (h *hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h.hijacked = true
	return nil, nil, nil
}

func TestStatusRecorder_Hijack(t *testing.T) {
	inner := &hijackWriter{ResponseWriter: httptest.NewRecorder()}

	var w http.ResponseWriter = NewStatusRecorder(inner)
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Fatal("StatusRecorder must implement http.Hijacker")
	}
	if _, _, err := hj.Hijack(); err != nil || !inner.hijacked {
		t.Errorf("Hijack did not reach the wrapped writer: err=%v", err)
	}
	if !w.(*StatusRecorder).Written() {
		t.Error("a hijacked response must count as written")
	}
}
