package server

import (
	"bufio"
	"io"
	"net"
	"net/http"
)

// StatusRecorder wraps an http.ResponseWriter and records the status code and
// the number of body bytes written, for logging and metrics middleware.
//
// It implements http.Flusher, http.Hijacker, io.ReaderFrom and Unwrap, so both
// type assertions and http.NewResponseController reach the wrapped writer.
// After a hijack, Status and BytesWritten do not describe what the handler
// wrote to the connection.
type StatusRecorder struct {
	http.ResponseWriter
	status      int
	bytes       int64
	wroteHeader bool
	hijacked    bool
}

// NewStatusRecorder wraps w.
func NewStatusRecorder(w http.ResponseWriter) *StatusRecorder {
	return &StatusRecorder{ResponseWriter: w}
}

// Status returns the status code sent to the client. It returns 200 when the
// handler has not set one, which is what net/http sends in that case.
func (s *StatusRecorder) Status() int {
	if !s.wroteHeader {
		return http.StatusOK
	}
	return s.status
}

// Written reports whether the handler took over the response: it set a final
// status code, wrote body bytes, flushed, or hijacked the connection.
func (s *StatusRecorder) Written() bool {
	return s.wroteHeader || s.hijacked
}

// BytesWritten returns the number of body bytes written.
func (s *StatusRecorder) BytesWritten() int64 {
	return s.bytes
}

// WriteHeader records the first final status code. Informational codes such
// as 103 Early Hints are passed through without being recorded, because
// net/http sends a final status after them. 101 Switching Protocols is final.
func (s *StatusRecorder) WriteHeader(status int) {
	if !s.wroteHeader && (status >= http.StatusOK || status == http.StatusSwitchingProtocols) {
		s.status = status
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *StatusRecorder) Write(b []byte) (int, error) {
	s.markImplicitOK()
	n, err := s.ResponseWriter.Write(b)
	s.bytes += int64(n)
	return n, err
}

// ReadFrom keeps the wrapped writer's io.ReaderFrom fast path (sendfile for
// http.ServeContent and io.Copy) working through the recorder.
func (s *StatusRecorder) ReadFrom(src io.Reader) (int64, error) {
	s.markImplicitOK()

	var (
		n   int64
		err error
	)
	if rf, ok := s.ResponseWriter.(io.ReaderFrom); ok {
		n, err = rf.ReadFrom(src)
	} else {
		n, err = io.Copy(writerOnly{s.ResponseWriter}, src)
	}

	s.bytes += n
	return n, err
}

// Flush flushes the wrapped writer when it supports flushing, and does nothing
// otherwise. Use http.NewResponseController to get an error instead.
func (s *StatusRecorder) Flush() {
	_ = s.FlushError()
}

// FlushError flushes the wrapped writer. It returns an error that matches
// http.ErrNotSupported when the wrapped writer cannot flush.
// http.ResponseController calls it in preference to Flush.
func (s *StatusRecorder) FlushError() error {
	err := http.NewResponseController(s.ResponseWriter).Flush()
	if err == nil {
		// A flush sends the headers, with 200 when no status was set.
		s.markImplicitOK()
	}
	return err
}

// Hijack hijacks the wrapped writer's connection. It returns an error that
// matches http.ErrNotSupported when the wrapped writer cannot be hijacked.
func (s *StatusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(s.ResponseWriter).Hijack()
	if err == nil {
		s.hijacked = true
	}
	return conn, rw, err
}

// Unwrap returns the wrapped writer for http.ResponseController.
func (s *StatusRecorder) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (s *StatusRecorder) markImplicitOK() {
	if !s.wroteHeader {
		s.status = http.StatusOK
		s.wroteHeader = true
	}
}

// writerOnly hides every method but Write, so io.Copy cannot call back into
// StatusRecorder.ReadFrom.
type writerOnly struct {
	io.Writer
}
