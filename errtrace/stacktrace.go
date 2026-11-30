package errtrace

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

type stacktrace struct {
	message  string
	cause    error
	file     string
	function string
	line     int
}

func (st *stacktrace) Error() string {
	return st.message
}

func (st *stacktrace) Unwrap() error {
	return st.cause
}

// LogValue logs the error as a group with its message and its stack, so any
// slog handler records the trace, including adapters such as
// zerolog.NewSlogHandler. It applies when the logged error is the traceable
// error itself, as with errtrace.Wrap(err) returned from a handler.
func (st *stacktrace) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("msg", st.message),
		slog.Any("stack", MarshalStack(st)),
	)
}

func red(s string) string  { return "\033[31m" + s + "\033[0m" }
func bold(s string) string { return "\033[1m" + s + "\033[0m" }

func stringer(err error) string {
	str := strings.Builder{}
	lastWasTraceable := false
	const indent = "    "

	for err != nil {
		traceable, ok := err.(*stacktrace) //nolint:errorlint
		if !ok {
			if !lastWasTraceable {
				str.WriteString(red(bold("error: ")))
				str.WriteRune('\n')
				str.WriteString(indent)
				str.WriteString(err.Error())
				str.WriteRune('\n')
			}

			maybeErr := errors.Unwrap(err)
			if maybeErr == nil {
				break
			}

			lastWasTraceable = false
			err = maybeErr

			continue
		}

		lastWasTraceable = true

		str.WriteString(red(bold("trace error: ")))

		str.WriteString(traceable.message)
		str.WriteRune('\n')

		// File and line numbers
		str.WriteString(indent)
		str.WriteString(traceable.file)
		str.WriteRune(':')
		fmt.Fprintf(&str, "%d", traceable.line)

		// Function
		str.WriteRune('\n')
		str.WriteString(indent)
		str.WriteString(indent)
		str.WriteString(traceable.function)
		str.WriteString("()")

		if traceable.cause != nil {
			str.WriteString(" -> ")
			str.WriteString(traceable.cause.Error())
			str.WriteRune('\n')
		}

		err = traceable.cause
	}

	return str.String()
}

func (st *stacktrace) String() string {
	return stringer(st)
}

// StackTraceData contains the data of a stacktrace. It is returned by TraceData.
// It is not meant to be used directly, but rather to be used by other packages.
type StackTraceData struct {
	Message  string // The message of the error
	File     string // The file of the caller of the Traceable function
	Function string // The function of the caller of the Traceable function
	Line     int    // The line number of the caller of the Traceable function
	Cause    error  // The underlying error wrapped by the Traceable function
}

// Loc returns a formatted string that contains the file, function and line number of the caller of the Traceable function.
//
// Example: "main.go:42 main.main"
func (s *StackTraceData) Loc() string {
	return fmt.Sprintf("%s:%d %s", s.File, s.Line, s.Function)
}

// TraceData returns the file, function and line number of the caller of the Traceable function.
func TraceData(err error) (*StackTraceData, error) {
	if !IsTraceable(err) {
		return nil, errors.New("error is not traceable")
	}

	trace := &stacktrace{}
	ok := errors.As(err, &trace)
	if !ok {
		return nil, errors.New("error is not traceable")
	}

	return &StackTraceData{
		Message:  trace.message,
		File:     trace.file,
		Function: trace.function,
		Line:     trace.line,
		Cause:    trace.cause,
	}, nil
}

// TraceString returns a string representation of the error and all its causes.
func TraceString(err error) string {
	return stringer(err)
}

// frame is used purely for marshalling the stacktrace to JSON.
// for the MarshalStack function.
type frame struct {
	Error    string `json:"error,omitempty"`
	Source   string `json:"source,omitempty"`
	Line     int    `json:"line,omitempty"`
	Function string `json:"func,omitempty"`
}

// MarshalStack implements a custom JSON marshaller for errors that are traceable.
// This was implemented for use within github.com/rs/zerolog package.
func MarshalStack(err error) any {
	var frames []frame

	for err != nil {
		traceable, ok := err.(*stacktrace) //nolint:errorlint
		if ok {
			frames = append(frames, frame{
				Error:    traceable.message,
				Source:   traceable.file,
				Line:     traceable.line,
				Function: traceable.function,
			})
		} else {
			// append the error for context
			frames = append(frames, frame{Error: err.Error()})
		}

		unwrapped := errors.Unwrap(err)
		if unwrapped == nil {
			break
		}

		err = unwrapped
		continue
	}

	return frames
}
