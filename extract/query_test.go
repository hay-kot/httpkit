package extract

import (
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func queryRequest(rawQuery string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)
}

// decodeAs adapts Query[T] to one signature, so a table row can pick its own
// target type.
func decodeAs[T any]() func(*http.Request) (any, error) {
	return func(r *http.Request) (any, error) {
		return Query[T](r)
	}
}

type status string

type qScalars struct {
	S     string  `query:"s"`
	B     bool    `query:"b"`
	I     int     `query:"i"`
	I8    int8    `query:"i8"`
	I64   int64   `query:"i64"`
	U     uint    `query:"u"`
	U8    uint8   `query:"u8"`
	U16   uint16  `query:"u16"`
	F32   float32 `query:"f32"`
	F64   float64 `query:"f64"`
	Named status  `query:"named"`
}

type qText struct {
	T  time.Time  `query:"t"`
	A  netip.Addr `query:"a"`
	TP *time.Time `query:"tp"`
}

type qPointers struct {
	S *string `query:"s"`
	I *int    `query:"i"`
	B *bool   `query:"b"`
}

type qSlices struct {
	S []string     `query:"s"`
	I []int        `query:"i"`
	A []netip.Addr `query:"a"`
	N []status     `query:"n"`
}

type qKeys struct {
	Tagged    string `query:"tagged"`
	StartTime string
	Opt       int    `query:"opt,omitempty"`
	NameOnly  string `query:",omitempty"`
	Skipped   string `query:"-"`
	hidden    string
}

type qJSON struct {
	AverageRating int               `json:"averageRating"`
	Search        string            `json:"search"          query:"q"`
	Internal      string            `json:"-"`
	Raw           map[string]string `json:"-"`
	Omit          string            `json:",omitempty"`
	Dash          string            `json:"-,"` //nolint:staticcheck // encoding/json names this key "-"; Query must agree.
	EmptyQuery    string            `json:"emptyQuery_json" query:",omitempty"`
	QueryKept     string            `json:"-"               query:""`
	Ignored       string            `json:"ignored"         query:"-"`
}

type qJSONRanks struct {
	Name    string
	JSONKey string `json:"name"`
	Over    string `json:"over"`
	Winner  string `query:"over"`
}

type page struct {
	Skip int `query:"skip"`
	Take int `query:"take"`
}

// Paging is exported so it can be embedded as a pointer.
type Paging struct {
	Skip int `query:"skip"`
}

type qEmbedValue struct {
	page
	Search string `query:"search"`
}

type qEmbedPointer struct {
	*Paging
	Search string `query:"search"`
}

type qEmbedHiddenPointer struct {
	*page
	Search string `query:"search"`
}

type qEmbedJSON struct {
	page `json:"page"`
}

type qEmbedJSONDash struct {
	page   `json:"-"`
	Search string `json:"search"`
}

type qOuterWins struct {
	page
	Take int `query:"take"`
}

type qOuterUntaggedWins struct {
	page
	Skip int
}

type deepX struct {
	X string `query:"x"`
}

type midX struct{ deepX }

type shallowX struct {
	X string `query:"x"`
}

type qShallowWins struct {
	midX
	shallowX
}

type qTaggedWins struct {
	Take  int
	Limit int `query:"take"`
}

type Node struct {
	*Node
	Name string `query:"name"`
}

func ptr[T any](v T) *T { return &v }

func TestQuery_Decode(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	tests := []struct {
		name   string
		query  string
		decode func(*http.Request) (any, error)
		want   any
	}{
		// types: each supported field type.
		{"types/string", "s=soup", decodeAs[qScalars](), qScalars{S: "soup"}},
		{"types/bool true", "b=true", decodeAs[qScalars](), qScalars{B: true}},
		{"types/bool 1", "b=1", decodeAs[qScalars](), qScalars{B: true}},
		{"types/bool T", "b=T", decodeAs[qScalars](), qScalars{B: true}},
		{"types/bool false", "b=false", decodeAs[qScalars](), qScalars{}},
		{"types/int negative", "i=-42", decodeAs[qScalars](), qScalars{I: -42}},
		{"types/int8 min", "i8=-128", decodeAs[qScalars](), qScalars{I8: math.MinInt8}},
		{"types/int8 max", "i8=127", decodeAs[qScalars](), qScalars{I8: math.MaxInt8}},
		{"types/int64 max", "i64=9223372036854775807", decodeAs[qScalars](), qScalars{I64: math.MaxInt64}},
		{"types/uint", "u=7", decodeAs[qScalars](), qScalars{U: 7}},
		{"types/uint8 max", "u8=255", decodeAs[qScalars](), qScalars{U8: math.MaxUint8}},
		{"types/uint16 max", "u16=65535", decodeAs[qScalars](), qScalars{U16: math.MaxUint16}},
		{"types/float32", "f32=1.5", decodeAs[qScalars](), qScalars{F32: 1.5}},
		{"types/float64 exponent", "f64=-2e3", decodeAs[qScalars](), qScalars{F64: -2000}},
		{"types/named string", "named=open", decodeAs[qScalars](), qScalars{Named: "open"}},
		{"types/time", "t=2026-01-02T03:04:05Z", decodeAs[qText](), qText{T: when}},
		{"types/netip", "a=10.0.0.1", decodeAs[qText](), qText{A: netip.MustParseAddr("10.0.0.1")}},
		{"types/pointer to text", "tp=2026-01-02T03:04:05Z", decodeAs[qText](), qText{TP: &when}},
		{"types/pointer string", "s=x", decodeAs[qPointers](), qPointers{S: ptr("x")}},
		{"types/pointer int", "i=0", decodeAs[qPointers](), qPointers{I: ptr(0)}},
		{"types/pointer bool false", "b=false", decodeAs[qPointers](), qPointers{B: ptr(false)}},
		{"types/pointer absent", "", decodeAs[qPointers](), qPointers{}},
		{"types/slice string", "s=a&s=b", decodeAs[qSlices](), qSlices{S: []string{"a", "b"}}},
		{"types/slice int", "i=1&i=2&i=3", decodeAs[qSlices](), qSlices{I: []int{1, 2, 3}}},
		{"types/slice text", "a=10.0.0.1&a=::1", decodeAs[qSlices](), qSlices{A: []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("::1")}}},
		{"types/slice named", "n=open&n=closed", decodeAs[qSlices](), qSlices{N: []status{"open", "closed"}}},
		{"types/slice no comma split", "s=a,b", decodeAs[qSlices](), qSlices{S: []string{"a,b"}}},
		{"types/pointer target", "skip=4", decodeAs[*page](), &page{Skip: 4}},

		// keys: how a key finds its field.
		{"keys/tag exact", "tagged=x", decodeAs[qKeys](), qKeys{Tagged: "x"}},
		{"keys/tag title case", "Tagged=x", decodeAs[qKeys](), qKeys{Tagged: "x"}},
		{"keys/tag upper case", "TAGGED=x", decodeAs[qKeys](), qKeys{Tagged: "x"}},
		{"keys/tag first case variant wins", "TAGGED=a&tagged=b", decodeAs[qKeys](), qKeys{Tagged: "a"}},
		{"keys/tag other case on page", "Take=5&SKIP=2", decodeAs[page](), page{Skip: 2, Take: 5}},
		{"keys/tag other case on embedded", "TAKE=5", decodeAs[qEmbedValue](), qEmbedValue{page: page{Take: 5}}},
		{"keys/untagged lower camel", "startTime=x", decodeAs[qKeys](), qKeys{StartTime: "x"}},
		{"keys/untagged any case", "STARTTIME=x", decodeAs[qKeys](), qKeys{StartTime: "x"}},
		{"keys/untagged first case variant wins", "starttime=a&StartTime=b", decodeAs[qKeys](), qKeys{StartTime: "a"}},
		{"keys/tag options ignored", "opt=3", decodeAs[qKeys](), qKeys{Opt: 3}},
		{"keys/empty tag name uses Go name", "nameonly=x", decodeAs[qKeys](), qKeys{NameOnly: "x"}},
		{"keys/dash skips", "Skipped=x&skipped=x&-=x", decodeAs[qKeys](), qKeys{}},
		{"keys/unexported skipped", "hidden=x", decodeAs[qKeys](), qKeys{}},
		{"keys/unknown ignored", "nope=1&tagged=x", decodeAs[qKeys](), qKeys{Tagged: "x"}},

		// json: untagged fields fall back to their json tag name.
		{"json/name", "averageRating=4", decodeAs[qJSON](), qJSON{AverageRating: 4}},
		{"json/name other case", "AVERAGERATING=4", decodeAs[qJSON](), qJSON{AverageRating: 4}},
		{"json/query tag wins", "q=a&search=b", decodeAs[qJSON](), qJSON{Search: "a"}},
		{"json/dash skips", "Internal=x&internal=x&Raw=x", decodeAs[qJSON](), qJSON{}},
		{"json/empty name uses Go name", "omit=x", decodeAs[qJSON](), qJSON{Omit: "x"}},
		{"json/dash comma names key dash", "-=x", decodeAs[qJSON](), qJSON{Dash: "x"}},
		{"json/empty query name falls back to json", "emptyQuery_json=x&EmptyQuery=y", decodeAs[qJSON](), qJSON{EmptyQuery: "x"}},
		{"json/dash ignored with query tag", "querykept=x", decodeAs[qJSON](), qJSON{QueryKept: "x"}},
		{"json/query dash wins over json name", "ignored=x", decodeAs[qJSON](), qJSON{}},
		{"json/json tag wins over Go name", "name=x", decodeAs[qJSONRanks](), qJSONRanks{JSONKey: "x"}},
		{"json/query tag wins over json tag", "over=x", decodeAs[qJSONRanks](), qJSONRanks{Winner: "x"}},

		// empty: an empty value counts as absent.
		{"empty/int", "i=", decodeAs[qScalars](), qScalars{}},
		{"empty/string", "s=", decodeAs[qScalars](), qScalars{}},
		{"empty/text not unmarshaled", "t=&a=", decodeAs[qText](), qText{}},
		{"empty/pointer stays nil", "s=&i=", decodeAs[qPointers](), qPointers{}},
		{"empty/slice skips empty", "s=&s=a&s=", decodeAs[qSlices](), qSlices{S: []string{"a"}}},
		{"empty/key without equals", "s", decodeAs[qScalars](), qScalars{}},

		// repeat: single-value fields take the first value.
		{"repeat/first wins", "i=1&i=2", decodeAs[qScalars](), qScalars{I: 1}},
		{"repeat/empty first wins", "i=&i=2", decodeAs[qScalars](), qScalars{}},
		{"repeat/bad later value ignored", "i=1&i=x", decodeAs[qScalars](), qScalars{I: 1}},

		// escape: splitting and unescaping, as url.ParseQuery does.
		{"escape/plus is space", "s=a+b", decodeAs[qScalars](), qScalars{S: "a b"}},
		{"escape/percent", "s=a%20b%26c", decodeAs[qScalars](), qScalars{S: "a b&c"}},
		{"escape/escaped key", "%73=x", decodeAs[qScalars](), qScalars{S: "x"}},
		{"escape/bad escape pair skipped", "s=%zz&i=1", decodeAs[qScalars](), qScalars{I: 1}},
		{"escape/semicolon pair skipped", "s=a;b&i=2", decodeAs[qScalars](), qScalars{I: 2}},
		{"escape/empty pairs", "&&i=3&", decodeAs[qScalars](), qScalars{I: 3}},
		{"escape/equals in value", "s=a=b", decodeAs[qScalars](), qScalars{S: "a=b"}},

		// embed: embedded struct fields and their precedence.
		{"embed/value", "skip=1&take=2&search=x", decodeAs[qEmbedValue](), qEmbedValue{page: page{Skip: 1, Take: 2}, Search: "x"}},
		{"embed/pointer nil when unused", "search=x", decodeAs[qEmbedPointer](), qEmbedPointer{Search: "x"}},
		{"embed/pointer allocated when used", "skip=3", decodeAs[qEmbedPointer](), qEmbedPointer{Paging: &Paging{Skip: 3}}},
		{"embed/unexported pointer skipped", "skip=3&search=x", decodeAs[qEmbedHiddenPointer](), qEmbedHiddenPointer{Search: "x"}},
		{"embed/outer wins", "take=5", decodeAs[qOuterWins](), qOuterWins{Take: 5}},
		{"embed/outer untagged wins over inner tagged", "skip=1", decodeAs[qOuterUntaggedWins](), qOuterUntaggedWins{Skip: 1}},
		{"embed/shallower wins", "x=1", decodeAs[qShallowWins](), qShallowWins{shallowX: shallowX{X: "1"}}},
		{"embed/tagged wins at same depth", "take=3", decodeAs[qTaggedWins](), qTaggedWins{Limit: 3}},
		{"embed/json tag on embedded struct ignored", "skip=1", decodeAs[qEmbedJSON](), qEmbedJSON{page: page{Skip: 1}}},
		{"embed/json dash skips embedded struct", "skip=1&search=x", decodeAs[qEmbedJSONDash](), qEmbedJSONDash{Search: "x"}},
		{"embed/self embedding stops", "name=a", decodeAs[Node](), Node{Name: "a"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.decode(queryRequest(tc.query))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("query %q:\ngot  %+v\nwant %+v", tc.query, got, tc.want)
			}
		})
	}
}

func TestQuery_UnexportedFieldUntouched(t *testing.T) {
	got, err := Query[qKeys](queryRequest("hidden=x"))
	if err != nil || got.hidden != "" {
		t.Errorf("got %q, %v, want the unexported field left alone", got.hidden, err)
	}
}

func TestQuery_ParseErrors(t *testing.T) {
	tests := []struct {
		name   string
		query  string
		decode func(*http.Request) (any, error)
		key    string
		cause  error // nil when the cause has no sentinel to match
	}{
		{"int syntax", "i=abc", decodeAs[qScalars](), "i", strconv.ErrSyntax},
		{"int fraction", "i=1.5", decodeAs[qScalars](), "i", strconv.ErrSyntax},
		{"int8 overflow", "i8=128", decodeAs[qScalars](), "i8", strconv.ErrRange},
		{"int8 underflow", "i8=-129", decodeAs[qScalars](), "i8", strconv.ErrRange},
		{"uint negative", "u=-1", decodeAs[qScalars](), "u", strconv.ErrSyntax},
		{"uint8 overflow", "u8=256", decodeAs[qScalars](), "u8", strconv.ErrRange},
		{"bool", "b=maybe", decodeAs[qScalars](), "b", strconv.ErrSyntax},
		{"float syntax", "f64=x", decodeAs[qScalars](), "f64", strconv.ErrSyntax},
		{"float32 overflow", "f32=1e300", decodeAs[qScalars](), "f32", strconv.ErrRange},
		{"float NaN", "f64=NaN", decodeAs[qScalars](), "f64", errNotFinite},
		{"float Inf", "f64=-Inf", decodeAs[qScalars](), "f64", errNotFinite},
		{"text time", "t=yesterday", decodeAs[qText](), "t", nil},
		{"text netip", "a=nope", decodeAs[qText](), "a", nil},
		{"pointer field", "i=x", decodeAs[qPointers](), "i", strconv.ErrSyntax},
		{"slice element", "i=1&i=x", decodeAs[qSlices](), "i", strconv.ErrSyntax},
		{"first failure in client order", "i8=999&i=x", decodeAs[qScalars](), "i8", strconv.ErrRange},
		{"key as sent for untagged", "STARTTIME=x&opt=x", decodeAs[qKeys](), "opt", strconv.ErrSyntax},
		{"escaped key reported unescaped", "%69=x", decodeAs[qScalars](), "i", strconv.ErrSyntax},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.decode(queryRequest(tc.query))

			var qe *QueryError
			if !errors.As(err, &qe) {
				t.Fatalf("got %T %v, want *QueryError", err, err)
			}
			if qe.Key != tc.key {
				t.Errorf("key: got %q, want %q", qe.Key, tc.key)
			}
			if want := `invalid query parameter "` + tc.key + `"`; err.Error() != want {
				t.Errorf("message: got %q, want %q", err.Error(), want)
			}
			if qe.Err == nil {
				t.Error("cause: got nil, want the parse error")
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("cause: got %v, want %v", qe.Err, tc.cause)
			}
		})
	}
}

func TestQuery_InvalidTypes(t *testing.T) {
	type nested struct {
		Page page `query:"page"`
	}
	type withMap struct {
		M map[string]string
	}
	type withBytes struct {
		Data []byte `query:"data"`
	}
	type withInterface struct {
		V any
	}
	type withChan struct {
		C chan int
	}
	type doublePointer struct {
		P **int
	}
	type sliceOfSlices struct {
		S [][]string
	}
	type duplicateTags struct {
		From string `query:"from"`
		To   string `query:"from"`
	}
	type duplicateCase struct {
		A string `query:"key"`
		B string `query:"KEY"`
	}
	type duplicateFoldedRune struct {
		LongS string `query:"ſ"`
		S     string `query:"s"`
	}
	type duplicateJSON struct {
		From string `json:"from"`
		To   string `json:"FROM"`
	}
	type duplicateLetterCase struct {
		Lower string `query:"a"`
		Upper string `query:"A"`
	}

	tests := []struct {
		name   string
		decode func(*http.Request) (any, error)
	}{
		{"nested struct", decodeAs[nested]()},
		{"map", decodeAs[withMap]()},
		{"[]byte", decodeAs[withBytes]()},
		{"interface", decodeAs[withInterface]()},
		{"chan", decodeAs[withChan]()},
		{"pointer to pointer", decodeAs[doublePointer]()},
		{"slice of slices", decodeAs[sliceOfSlices]()},
		{"two tags with one key", decodeAs[duplicateTags]()},
		{"two tags with one key in other case", decodeAs[duplicateCase]()},
		{"two one-letter tags in other case", decodeAs[duplicateLetterCase]()},
		{"two tags that fold to one key", decodeAs[duplicateFoldedRune]()},
		{"two json tags with one key in other case", decodeAs[duplicateJSON]()},
		{"non-struct", decodeAs[int]()},
		{"pointer to non-struct", decodeAs[*int]()},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.decode(queryRequest(""))
			if err == nil {
				t.Fatal("got nil, want an error for an invalid type")
			}
			var qe *QueryError
			if errors.As(err, &qe) {
				t.Errorf("got *QueryError %v, want a plain error: the type is the bug, not the request", err)
			}
			if !strings.HasPrefix(err.Error(), "extract: Query") {
				t.Errorf("message %q must name extract.Query", err.Error())
			}
		})
	}

	type skippedMap struct {
		M map[string]string `query:"-"`
	}
	if _, err := Query[skippedMap](queryRequest("")); err != nil {
		t.Errorf("skipped map: got %v, want nil", err)
	}
}

type validatedQuery struct {
	Take int `query:"take"`
}

var errTakeTooLarge = errors.New("take must be at most 10")

func (q validatedQuery) Validate() error {
	if q.Take > 10 {
		return errTakeTooLarge
	}
	return nil
}

type pointerValidatedQuery struct {
	Take int `query:"take"`
}

func (q *pointerValidatedQuery) Validate() error {
	if q.Take > 10 {
		return errTakeTooLarge
	}
	return nil
}

func TestQuery_Validation(t *testing.T) {
	tests := []struct {
		name    string
		query   string
		decode  func(*http.Request) (any, error)
		wantErr error
		wantQE  bool
	}{
		{"value receiver passes", "take=3", decodeAs[validatedQuery](), nil, false},
		{"value receiver fails", "take=11", decodeAs[validatedQuery](), errTakeTooLarge, false},
		{"pointer receiver fails", "take=11", decodeAs[pointerValidatedQuery](), errTakeTooLarge, false},
		{"pointer target fails", "take=11", decodeAs[*pointerValidatedQuery](), errTakeTooLarge, false},
		{"parse error skips Validate", "take=x", decodeAs[validatedQuery](), nil, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.decode(queryRequest(tc.query))

			var qe *QueryError
			switch {
			case tc.wantQE:
				if !errors.As(err, &qe) || errors.Is(err, errTakeTooLarge) {
					t.Errorf("got %v, want a *QueryError without Validate", err)
				}
			case tc.wantErr != nil:
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("got %v, want %v", err, tc.wantErr)
				}
			default:
				if err != nil {
					t.Errorf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestQuery_SetValidator(t *testing.T) {
	t.Cleanup(func() { SetValidator(nil) })

	var seen any
	SetValidator(func(v any) error {
		seen = v
		return nil
	})

	for _, decode := range []func(*http.Request) (any, error){decodeAs[page](), decodeAs[*page]()} {
		seen = nil
		if _, err := decode(queryRequest("take=1")); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if p, ok := seen.(*page); !ok || p.Take != 1 {
			t.Errorf("got %#v, want the decoded *page", seen)
		}
	}
}

type fuzzQuery struct {
	A []string `query:"a"`
	B string   `query:"b"`
	C []string `query:"a b"`
}

// FuzzQuery_MatchesParseQuery checks that Query splits and unescapes the raw
// query the same way as url.ParseQuery, which Query does not call.
func FuzzQuery_MatchesParseQuery(f *testing.F) {
	for _, seed := range []string{
		"a=1&a=2&b=x", "a=%zz&a=ok", "a=1;b=2&b=3", "b=&b=2", "a+b=1&a%20b=2",
		"a=x%26y&b=%3D", "&&a=&a=1=2", "b", "a=+&b=%2B",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		values, _ := url.ParseQuery(raw)
		r := &http.Request{URL: &url.URL{RawQuery: raw}}

		got, err := Query[fuzzQuery](r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		want := fuzzQuery{A: nonEmpty(values["a"]), C: nonEmpty(values["a b"])}
		if b := values["b"]; len(b) > 0 {
			want.B = b[0]
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("raw %q: got %+v, want %+v", raw, got, want)
		}
	})
}

func nonEmpty(vals []string) []string {
	var out []string
	for _, v := range vals {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
