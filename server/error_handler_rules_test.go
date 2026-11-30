package server

import (
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"reflect"
	"testing"

	"github.com/hay-kot/httpkit/errtrace"
	"github.com/hay-kot/httpkit/extract"
)

// builtinResponseRef is the contract for builtinResponse: each rule in order,
// matched with errors.As or errors.Is. builtinResponse can change for speed,
// but it must give the same result as this for every error.
func builtinResponseRef(err error) *ErrorBuilder {
	var (
		tooLarge  *http.MaxBytesError
		fields    extract.FieldErrors
		fieldsPtr *extract.FieldErrors
		param     *extract.ParamError
		body      *extract.BodyError
	)

	switch {
	case errors.As(err, &tooLarge):
		return Err(err).Status(http.StatusRequestEntityTooLarge).Msg("request body too large")
	case errors.As(err, &fields):
		return fieldErrorResponse(err, fields)
	case errors.As(err, &fieldsPtr) && fieldsPtr != nil:
		return fieldErrorResponse(err, *fieldsPtr)
	case errors.As(err, &param):
		return Err(err).Status(http.StatusBadRequest).Msg(param.Error())
	case errors.As(err, &body):
		return Err(err).Status(http.StatusBadRequest).Msg(body.Error())
	case errors.Is(err, extract.ErrNoBody):
		return Err(err).Status(http.StatusBadRequest).Msg(extract.ErrNoBody.Error())
	}

	return nil
}

// isNoBody matches extract.ErrNoBody through an Is method.
type isNoBody struct{}

func (isNoBody) Error() string        { return "custom is" }
func (isNoBody) Is(target error) bool { return target == extract.ErrNoBody }

// asBody becomes a *extract.BodyError through an As method.
type asBody struct{}

func (asBody) Error() string { return "custom as" }

func (asBody) As(target any) bool {
	if p, ok := target.(**extract.BodyError); ok {
		*p = &extract.BodyError{Err: errors.New("from As")}
		return true
	}
	return false
}

var (
	ruleFields   = extract.FieldErrors{{Field: "a", Message: "bad"}}
	ruleTooLarge = &http.MaxBytesError{Limit: 1}
)

func TestBuiltinResponse_RuleOrder(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int // 0 means no built-in rule matches
	}{
		{"deep wrap", fmt.Errorf("a: %w", fmt.Errorf("b: %w", ruleFields)), 422},
		{"errtrace wrap", errtrace.Wrap(ruleFields), 422},
		{"join fields first", errors.Join(ruleFields, ruleTooLarge), 413},
		{"join too large first", errors.Join(ruleTooLarge, ruleFields), 413},
		{"too large deeper than fields", fmt.Errorf("%w", errors.Join(ruleFields, fmt.Errorf("x: %w", ruleTooLarge))), 413},
		{"no body before fields", fmt.Errorf("%w: %w", extract.ErrNoBody, ruleFields), 422},
		{"body error wraps fields", &extract.BodyError{Err: ruleFields}, 422},
		{"custom Is", fmt.Errorf("x: %w", isNoBody{}), 400},
		{"custom As", fmt.Errorf("x: %w", asBody{}), 400},
		{"nil *FieldErrors", (*extract.FieldErrors)(nil), 0},
		{"no match", fmt.Errorf("x: %w", errors.New("db down")), 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := 0
			if b := builtinResponse(tc.err); b != nil {
				got = b.status
			}
			if got != tc.want {
				t.Errorf("got %d, want %d", got, tc.want)
			}
			assertSameAsRef(t, tc.err)
		})
	}
}

// TestBuiltinResponse_MatchesRef compares builtinResponse with the reference on
// random error chains.
func TestBuiltinResponse_MatchesRef(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	buf := make([]byte, 24)
	for i := 0; i < 20000; i++ {
		rng.Read(buf)
		assertSameAsRef(t, buildErrorChain(buf))
	}
}

func FuzzBuiltinResponse_MatchesRef(f *testing.F) {
	f.Add([]byte{12, 1, 4})
	f.Add([]byte{14, 1})
	f.Add([]byte{13, 6, 1})
	f.Add([]byte{10, 7})
	f.Add([]byte{10, 8})
	f.Fuzz(func(t *testing.T, data []byte) {
		assertSameAsRef(t, buildErrorChain(data))
	})
}

func assertSameAsRef(t *testing.T, err error) {
	t.Helper()

	got, want := builtinResponse(err), builtinResponseRef(err)
	if (got == nil) != (want == nil) {
		t.Fatalf("%v: got %v, want %v", err, got, want)
	}
	if got == nil {
		return
	}
	if got.status != want.status || got.msg != want.msg || !reflect.DeepEqual(got.data, want.data) || !reflect.DeepEqual(got.err, want.err) {
		t.Fatalf("%v: got {%d %q %v}, want {%d %q %v}", err, got.status, got.msg, got.data, want.status, want.msg, want.data)
	}
}

// buildErrorChain builds an error tree from data. Each byte picks a leaf error
// or a wrapper, so the fuzzer can explore wrap order, joins and nesting.
func buildErrorChain(data []byte) error {
	pos := 0
	next := func() byte {
		if pos >= len(data) {
			return 0
		}
		b := data[pos]
		pos++
		return b
	}

	var build func(depth int) error
	build = func(depth int) error {
		op := next() % 16
		if depth >= 4 && op >= 10 {
			op %= 10
		}

		switch op {
		case 1:
			return extract.FieldErrors{{Field: "a", Message: "bad"}}
		case 2:
			return &extract.FieldErrors{{Field: "b", Message: "worse"}}
		case 3:
			// fmt.Errorf recovers the panic from Error on a nil pointer. Other
			// wrappers, such as errtrace.Wrap, call Error directly.
			return fmt.Errorf("nil: %w", (*extract.FieldErrors)(nil))
		case 4:
			return &http.MaxBytesError{Limit: 1}
		case 5:
			return &extract.ParamError{Key: "id", Msg: "invalid value"}
		case 6:
			return extract.ErrNoBody
		case 7:
			return isNoBody{}
		case 8:
			return asBody{}
		case 9:
			return &extract.BodyError{Err: errors.New("syntax")}
		case 10:
			return fmt.Errorf("wrap: %w", build(depth+1))
		case 11:
			return errtrace.Wrap(build(depth + 1))
		case 12:
			return errors.Join(build(depth+1), build(depth+1))
		case 13:
			return fmt.Errorf("%w; %w", build(depth+1), build(depth+1))
		case 14:
			return &extract.BodyError{Err: build(depth + 1)}
		case 15:
			return &extract.ParamError{Key: "k", Msg: "m", Err: build(depth + 1)}
		default:
			return errors.New("plain")
		}
	}

	return build(0)
}

var sinkRule *ErrorBuilder

func BenchmarkBuiltinResponse(b *testing.B) {
	wrap := func(err error) error { return fmt.Errorf("svc: %w", fmt.Errorf("repo: %w", err)) }

	for _, c := range []struct {
		name string
		err  error
	}{
		{"fields", wrap(ruleFields)},
		{"too-large", wrap(ruleTooLarge)},
		{"no-body", wrap(extract.ErrNoBody)},
		{"join", wrap(errors.Join(errors.New("other"), ruleFields))},
		{"no-match", wrap(errors.New("db down"))},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				sinkRule = builtinResponse(c.err)
			}
		})
	}
}
