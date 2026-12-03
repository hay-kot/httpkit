package extract

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type qSep struct {
	Status []string     `query:"status,sep=,"`
	IDs    []int        `query:"ids,sep=|"`
	Addrs  []netip.Addr `query:"addrs,sep=,"`
	Multi  []string     `query:"multi,sep=::"`
	Opts   []string     `query:"opts,omitempty,sep=,"`
	Plain  []string     `query:"plain"`
}

type qSepFallback struct {
	Tags  []string `json:"tags"    query:",sep=,"`
	Names []string `query:",sep=|"`
}

type qSepPreset struct {
	Status []string `query:"status,sep=,"`
}

func TestQuery_Sep(t *testing.T) {
	tests := []struct {
		name   string
		query  string
		decode func(*http.Request) (any, error)
		want   any
	}{
		{"separated", "status=a,b", decodeAs[qSep](), qSep{Status: []string{"a", "b"}}},
		{"repeated", "status=a&status=b", decodeAs[qSep](), qSep{Status: []string{"a", "b"}}},
		{"mixed", "status=a,b&status=c", decodeAs[qSep](), qSep{Status: []string{"a", "b", "c"}}},
		{"mixed repeated first", "status=a&status=b,c", decodeAs[qSep](), qSep{Status: []string{"a", "b", "c"}}},
		{"single value", "status=a", decodeAs[qSep](), qSep{Status: []string{"a"}}},
		{"escaped separator splits", "status=a%2Cb", decodeAs[qSep](), qSep{Status: []string{"a", "b"}}},
		{"other case key", "STATUS=a,b", decodeAs[qSep](), qSep{Status: []string{"a", "b"}}},
		{"empty parts skipped", "status=,a,,b,", decodeAs[qSep](), qSep{Status: []string{"a", "b"}}},
		{"only separators is absent", "status=,,", decodeAs[qSep](), qSep{}},
		{"empty value is absent", "status=&status=a", decodeAs[qSep](), qSep{Status: []string{"a"}}},
		{"whitespace kept", "status=a,+b+,c", decodeAs[qSep](), qSep{Status: []string{"a", " b ", "c"}}},
		{"ints", "ids=1|2|3", decodeAs[qSep](), qSep{IDs: []int{1, 2, 3}}},
		{"ints mixed", "ids=1|2&ids=3", decodeAs[qSep](), qSep{IDs: []int{1, 2, 3}}},
		{"ints comma not a separator", "status=1|2", decodeAs[qSep](), qSep{Status: []string{"1|2"}}},
		{"text unmarshaler", "addrs=10.0.0.1,::1", decodeAs[qSep](), qSep{Addrs: []netip.Addr{netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("::1")}}},
		{"multi-byte separator", "multi=a::b:c", decodeAs[qSep](), qSep{Multi: []string{"a", "b:c"}}},
		{"after other options", "opts=a,b", decodeAs[qSep](), qSep{Opts: []string{"a", "b"}}},
		{"field without sep unchanged", "plain=a,b", decodeAs[qSep](), qSep{Plain: []string{"a,b"}}},
		{"empty name uses json name", "tags=a,b", decodeAs[qSepFallback](), qSepFallback{Tags: []string{"a", "b"}}},
		{"empty name uses Go name", "names=a|b", decodeAs[qSepFallback](), qSepFallback{Names: []string{"a", "b"}}},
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

func TestQueryInto_Sep(t *testing.T) {
	tests := []struct {
		name  string
		query string
		want  []string
	}{
		{"absent keeps preset", "", []string{"x", "y"}},
		{"empty parts keep preset", "status=,,", []string{"x", "y"}},
		{"separated replaces preset", "status=a,b", []string{"a", "b"}},
		{"empty parts then value replaces preset", "status=,&status=a", []string{"a"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := qSepPreset{Status: []string{"x", "y"}}
			if err := QueryInto(queryRequest(tc.query), &got); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got.Status, tc.want) {
				t.Errorf("query %q: got %q, want %q", tc.query, got.Status, tc.want)
			}
		})
	}
}

func TestQuery_SepParseErrors(t *testing.T) {
	tests := []struct {
		name  string
		query string
		key   string
	}{
		{"bad part", "ids=1|x", "ids"},
		{"whitespace not trimmed for numbers", "ids=1|+2", "ids"},
		{"bad part in later value", "ids=1&ids=2|x", "ids"},
		{"key as sent", "IDS=x", "IDS"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Query[qSep](queryRequest(tc.query))
			var qe *QueryError
			if !errors.As(err, &qe) {
				t.Fatalf("got %T %v, want *QueryError", err, err)
			}
			if qe.Key != tc.key {
				t.Errorf("key: got %q, want %q", qe.Key, tc.key)
			}
			if !errors.Is(err, strconv.ErrSyntax) {
				t.Errorf("cause: got %v, want %v", qe.Err, strconv.ErrSyntax)
			}
		})
	}
}

type sepUnmarshaler []string

func (s *sepUnmarshaler) UnmarshalQuery(vals []string) error {
	*s = vals
	return nil
}

func TestQuery_SepInvalidTypes(t *testing.T) {
	type onString struct {
		S string `query:"s,sep=,"`
	}
	type onPointer struct {
		S *string `query:"s,sep=,"`
	}
	type onUnmarshaler struct {
		U sepUnmarshaler `query:"u,sep=,"`
	}
	type onUnmarshalerSlice struct {
		U []upperQuery `query:"u,sep=,"`
	}
	type onBytes struct {
		B []byte `query:"b,sep=,"`
	}
	type emptySep struct {
		S []string `query:"s,sep="`
	}
	type emptySepNoName struct {
		S []string `query:",sep="`
	}
	type onTextSlice struct {
		IP net.IP `query:"ip,sep=,"`
	}
	type onEmbedded struct {
		page `query:",sep=,"`
	}

	tests := []struct {
		name    string
		decode  func(*http.Request) (any, error)
		message string
	}{
		{"string", decodeAs[onString](), "sep option on a field that takes one value"},
		{"pointer", decodeAs[onPointer](), "sep option on a field that takes one value"},
		{"text unmarshaler slice type", decodeAs[onTextSlice](), "sep option on a field that takes one value"},
		{"query unmarshaler", decodeAs[onUnmarshaler](), "sep option on a QueryUnmarshaler"},
		{"slice of query unmarshaler", decodeAs[onUnmarshalerSlice](), "unsupported type"},
		{"[]byte", decodeAs[onBytes](), "unsupported type"},
		{"empty sep", decodeAs[emptySep](), "empty sep option"},
		{"empty sep without name", decodeAs[emptySepNoName](), "empty sep option"},
		{"embedded struct", decodeAs[onEmbedded](), "sep option on an embedded struct"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.decode(queryRequest(""))
			if err == nil {
				t.Fatal("got nil, want an error for an invalid type")
			}
			var qe *QueryError
			if errors.As(err, &qe) {
				t.Errorf("got *QueryError %v, want a plain error", err)
			}
			if !strings.HasPrefix(err.Error(), "extract: Query") || !strings.Contains(err.Error(), tc.message) {
				t.Errorf("message %q: want the extract.Query prefix and %q", err.Error(), tc.message)
			}
		})
	}
}

func TestParseQueryTag(t *testing.T) {
	tests := []struct {
		tag    string
		name   string
		sep    string
		hasSep bool
	}{
		{"", "", "", false},
		{"kind", "kind", "", false},
		{"kind,omitempty", "kind", "", false},
		{"kind,sep=,", "kind", ",", true},
		{"kind,sep=,,", "kind", ",,", true},
		{"kind,sep=|", "kind", "|", true},
		{"kind,omitempty,sep=,", "kind", ",", true},
		{"kind,sep=,omitempty", "kind", ",omitempty", true},
		{",sep=,", "", ",", true},
		{"-,sep=,", "-", ",", true},
		{"kind,sep=", "kind", "", true},
	}

	for _, tc := range tests {
		t.Run(tc.tag, func(t *testing.T) {
			name, sep, hasSep := parseQueryTag(tc.tag)
			if name != tc.name || sep != tc.sep || hasSep != tc.hasSep {
				t.Errorf("got (%q, %q, %v), want (%q, %q, %v)", name, sep, hasSep, tc.name, tc.sep, tc.hasSep)
			}
		})
	}
}

func TestQuery_SepIgnoredOnSkippedFields(t *testing.T) {
	type skipped struct {
		hidden []string `query:"hidden,sep="`
		Dash   []string `query:"-,sep="`
		Y      string   `query:"y"`
	}
	got, err := Query[skipped](queryRequest("y=a"))
	if err != nil || got.Y != "a" || got.hidden != nil {
		t.Errorf("got %+v, %v, want Y=a and no error", got, err)
	}
}
