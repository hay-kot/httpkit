package extract

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"testing"
	"time"
)

func queryRequest(rawQuery string) *http.Request {
	return httptest.NewRequest(http.MethodGet, "/?"+rawQuery, nil)
}

type page struct {
	Skip int `query:"skip"`
	Take int `query:"take"`
}

// Paging is exported so it can be embedded as a pointer.
type Paging struct {
	Skip int `query:"skip"`
}

type status string

type listQuery struct {
	page

	Search   string       `query:"search"`
	Tags     []string     `query:"tags"`
	Statuses []status     `query:"status"`
	Archived *bool        `query:"archived"`
	Since    *time.Time   `query:"since"`
	Addr     netip.Addr   `query:"addr"`
	Addrs    []netip.Addr `query:"addrs"`
	Ratio    float64      `query:"ratio"`
	Small    int8         `query:"small"`
	Count    uint16       `query:"count,omitempty"`
	Internal string       `query:"-"`
	Untagged string
	hidden   string
}

func TestQuery(t *testing.T) {
	r := queryRequest("skip=10&take=20&search=soup&tags=a&tags=b&status=open&archived=true" +
		"&since=2026-01-02T03:04:05Z&addr=10.0.0.1&addrs=10.0.0.2&addrs=10.0.0.3" +
		"&ratio=0.5&small=-3&count=7&Internal=x&untagged=yes&hidden=x&unknown=1")

	got, err := Query[listQuery](r)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	archived := true
	since := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	want := listQuery{
		page:     page{Skip: 10, Take: 20},
		Search:   "soup",
		Tags:     []string{"a", "b"},
		Statuses: []status{"open"},
		Archived: &archived,
		Since:    &since,
		Addr:     netip.MustParseAddr("10.0.0.1"),
		Addrs:    []netip.Addr{netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("10.0.0.3")},
		Ratio:    0.5,
		Small:    -3,
		Count:    7,
		Untagged: "yes",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if got.hidden != "" {
		t.Errorf("got hidden %q, want unexported fields skipped", got.hidden)
	}
}

func TestQuery_EmptyValues(t *testing.T) {
	got, err := Query[listQuery](queryRequest("take=&search=&tags=&tags=a&tags=&archived=&addr=&since=&addrs="))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := listQuery{Tags: []string{"a"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestQuery_FirstValueWins(t *testing.T) {
	got, err := Query[page](queryRequest("take=1&take=2"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Take != 1 {
		t.Errorf("got take %d, want 1", got.Take)
	}
}

func TestQuery_KeyMatching(t *testing.T) {
	type q struct {
		StartTime string
		Take      int `query:"take"`
	}

	got, err := Query[q](queryRequest("STARTTIME=a&Take=5"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.StartTime != "a" {
		t.Errorf("untagged field: got %q, want a case-insensitive match", got.StartTime)
	}
	if got.Take != 0 {
		t.Errorf("tagged field: got %d, want no match for a key of a different case", got.Take)
	}
}

func TestQuery_Embedded(t *testing.T) {
	type outer struct {
		*Paging
		Take int `query:"take"`
	}

	got, err := Query[outer](queryRequest("take=5"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Take != 5 {
		t.Errorf("got outer take %d, want 5", got.Take)
	}
	if got.Paging != nil {
		t.Errorf("got embedded pointer %+v, want nil when none of its keys are sent", got.Paging)
	}

	got, err = Query[outer](queryRequest("skip=3"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Paging == nil || got.Skip != 3 {
		t.Errorf("got %+v, want the embedded pointer allocated with skip 3", got.Paging)
	}

	// reflect cannot allocate an unexported embedded pointer, so its fields
	// are not read.
	type hiddenOuter struct {
		*page
	}
	hidden, err := Query[hiddenOuter](queryRequest("skip=3"))
	if err != nil || hidden.page != nil {
		t.Errorf("got %+v, %v, want the unexported embedded pointer skipped", hidden.page, err)
	}
}

type Node struct {
	*Node
	Name string `query:"name"`
}

func TestQuery_RecursiveEmbedding(t *testing.T) {
	got, err := Query[Node](queryRequest("name=a"))
	if err != nil || got.Name != "a" || got.Node != nil {
		t.Errorf("got %+v, %v, want the outer name only", got, err)
	}
}

type deepX struct {
	X string `query:"x"`
}

type midX struct{ deepX }

type shallowX struct {
	X string `query:"x"`
}

func TestQuery_ShallowerFieldWins(t *testing.T) {
	type q struct {
		midX
		shallowX
	}

	got, err := Query[q](queryRequest("x=1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.X != "1" || got.midX.X != "" {
		t.Errorf("got %+v, want the depth 1 field to win over depth 2", got)
	}
}

func TestQuery_OuterUntaggedWinsOverEmbeddedTagged(t *testing.T) {
	type q struct {
		page
		Skip int
	}

	got, err := Query[q](queryRequest("skip=1"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Skip != 1 || got.page.Skip != 0 {
		t.Errorf("got outer %d, embedded %d, want the outer field to win", got.Skip, got.page.Skip)
	}
}

func TestQuery_SameDepthKeys(t *testing.T) {
	type tagWins struct {
		Take  int
		Limit int `query:"take"`
	}
	got, err := Query[tagWins](queryRequest("take=3"))
	if err != nil || got.Limit != 3 || got.Take != 0 {
		t.Errorf("got %+v, %v, want the tagged field to win", got, err)
	}

	type duplicate struct {
		From string `query:"from"`
		To   string `query:"from"`
	}
	if _, err := Query[duplicate](queryRequest("from=a")); err == nil {
		t.Error("got nil, want an error for two fields with one key")
	}
}

func TestQuery_ErrorUsesSentKey(t *testing.T) {
	type q struct {
		StartTime *time.Time
	}

	_, err := Query[q](queryRequest("startTime=bad"))
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Key != "startTime" {
		t.Errorf("got %v, want a *QueryError with the key as sent", err)
	}
	var timeErr *time.ParseError
	if !errors.As(err, &timeErr) {
		t.Errorf("got %v, want the time.ParseError through Unwrap", err)
	}
}

func TestQuery_PointerType(t *testing.T) {
	got, err := Query[*page](queryRequest("skip=4"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got == nil || got.Skip != 4 {
		t.Errorf("got %+v, want &{Skip:4}", got)
	}
}

func TestQuery_ParseErrors(t *testing.T) {
	tests := []struct {
		query string
		key   string
		cause error
	}{
		{query: "since=yesterday", key: "since"},
		{query: "take=abc", key: "take", cause: strconv.ErrSyntax},
		{query: "skip=1.5", key: "skip", cause: strconv.ErrSyntax},
		{query: "ratio=NaN", key: "ratio", cause: errNotFinite},
		{query: "archived=maybe", key: "archived", cause: strconv.ErrSyntax},
		{query: "small=300", key: "small", cause: strconv.ErrRange},
		{query: "count=-1", key: "count", cause: strconv.ErrSyntax},
		{query: "addrs=10.0.0.1&addrs=nope", key: "addrs"},
		{query: "take=abc&skip=x", key: "take"},
	}

	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			_, err := Query[listQuery](queryRequest(tc.query))

			var qe *QueryError
			if !errors.As(err, &qe) || qe.Key != tc.key {
				t.Fatalf("got %v, want a *QueryError for %q", err, tc.key)
			}
			if want := `invalid query parameter "` + tc.key + `"`; qe.Error() != want {
				t.Errorf("message: got %q, want %q", qe.Error(), want)
			}
			if qe.Err == nil || (tc.cause != nil && !errors.Is(err, tc.cause)) {
				t.Errorf("cause: got %v, want %v", qe.Err, tc.cause)
			}
		})
	}
}

func TestQuery_FloatRange(t *testing.T) {
	type q struct {
		F float32 `query:"f"`
	}

	_, err := Query[q](queryRequest("f=1e300"))
	var qe *QueryError
	if !errors.As(err, &qe) || !errors.Is(err, strconv.ErrRange) {
		t.Errorf("got %v, want an out-of-range float rejected", err)
	}
}

func TestQuery_UnsupportedTypes(t *testing.T) {
	type nested struct {
		Page page `query:"page"`
	}
	type withMap struct {
		M map[string]string
	}
	type bytes struct {
		Data []byte `query:"data"`
	}
	type skipped struct {
		M map[string]string `query:"-"`
	}

	if _, err := Query[nested](queryRequest("")); err == nil {
		t.Error("nested struct: got nil, want an error")
	}
	if _, err := Query[withMap](queryRequest("")); err == nil {
		t.Error("map: got nil, want an error")
	}
	if _, err := Query[bytes](queryRequest("")); err == nil {
		t.Error("[]byte: got nil, want an error")
	}
	if _, err := Query[int](queryRequest("")); err == nil {
		t.Error("non-struct: got nil, want an error")
	}
	if _, err := Query[skipped](queryRequest("")); err != nil {
		t.Errorf("skipped map: got %v, want nil", err)
	}

	_, err := Query[withMap](queryRequest(""))
	var qe *QueryError
	if errors.As(err, &qe) {
		t.Errorf("got %v, want a plain error for a bad type", qe)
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

func TestQuery_Validator(t *testing.T) {
	_, err := Query[validatedQuery](queryRequest("take=11"))
	if !errors.Is(err, errTakeTooLarge) {
		t.Errorf("got %v, want the Validate error", err)
	}

	_, err = Query[validatedQuery](queryRequest("take=x"))
	var qe *QueryError
	if !errors.As(err, &qe) || errors.Is(err, errTakeTooLarge) {
		t.Errorf("got %v, want the parse error without Validate", err)
	}
}

func TestQuery_SetValidator(t *testing.T) {
	t.Cleanup(func() { SetValidator(nil) })

	var seen any
	SetValidator(func(v any) error {
		seen = v
		return nil
	})

	if _, err := Query[*page](queryRequest("take=1")); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p, ok := seen.(*page); !ok || p.Take != 1 {
		t.Errorf("got %#v, want the decoded *page", seen)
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
