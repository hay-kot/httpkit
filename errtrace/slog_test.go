package errtrace

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

func TestLogValue(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	err := Wrap(errors.New("db down"))
	logger.Error("request error", slog.Any("error", err))

	var record struct {
		Error struct {
			Msg   string  `json:"msg"`
			Stack []frame `json:"stack"`
		} `json:"error"`
	}
	if jerr := json.Unmarshal(buf.Bytes(), &record); jerr != nil {
		t.Fatalf("decode %q: %v", buf.String(), jerr)
	}

	if record.Error.Msg != "db down" {
		t.Errorf("msg: got %q", record.Error.Msg)
	}
	if len(record.Error.Stack) != 2 {
		t.Fatalf("stack: got %+v, want the trace frame and the cause", record.Error.Stack)
	}
	top := record.Error.Stack[0]
	if !strings.HasSuffix(top.Source, "slog_test.go") || !strings.Contains(top.Function, "TestLogValue") || top.Line == 0 {
		t.Errorf("top frame: got %+v, want this test's call site", top)
	}
	if record.Error.Stack[1].Error != "db down" {
		t.Errorf("cause frame: got %+v", record.Error.Stack[1])
	}
}

var _ slog.LogValuer = (*stacktrace)(nil)
