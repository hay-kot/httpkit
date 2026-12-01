package extract

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

type itemsQuery struct {
	WithUnchecked bool     `query:"withUnchecked"`
	Take          int      `query:"take"`
	Tags          []string `query:"tags"`
	Label         *string  `query:"label"`
}

type upperQuery string

func (u *upperQuery) UnmarshalQuery(vals []string) error {
	*u += upperQuery(strings.ToUpper(strings.Join(vals, ",")))
	return nil
}

type unmarshalPreset struct {
	U upperQuery `query:"u"`
}

func TestQueryInto(t *testing.T) {
	defaults := func() itemsQuery {
		return itemsQuery{WithUnchecked: true, Take: 20, Tags: []string{"a", "b"}, Label: ptr("all")}
	}

	tests := []struct {
		name  string
		query string
		want  itemsQuery
	}{
		{"absent keeps presets", "", defaults()},
		{"unknown key keeps presets", "other=1", defaults()},
		{"empty values keep presets", "withUnchecked=&take=&tags=&label=", defaults()},
		{"bool false overwrites true", "withUnchecked=false", itemsQuery{Take: 20, Tags: []string{"a", "b"}, Label: ptr("all")}},
		{"int overwrites", "take=5", itemsQuery{WithUnchecked: true, Take: 5, Tags: []string{"a", "b"}, Label: ptr("all")}},
		{"pointer overwrites", "label=mine", itemsQuery{WithUnchecked: true, Take: 20, Tags: []string{"a", "b"}, Label: ptr("mine")}},
		{"slice replaces preset", "tags=c", itemsQuery{WithUnchecked: true, Take: 20, Tags: []string{"c"}, Label: ptr("all")}},
		{"slice takes every value", "tags=c&tags=d&tags=e", itemsQuery{WithUnchecked: true, Take: 20, Tags: []string{"c", "d", "e"}, Label: ptr("all")}},
		{"slice skips empty then replaces", "tags=&tags=c", itemsQuery{WithUnchecked: true, Take: 20, Tags: []string{"c"}, Label: ptr("all")}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := defaults()
			if err := QueryInto(queryRequest(tc.query), &got); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("query %q:\n got  %+v\n want %+v", tc.query, got, tc.want)
			}
		})
	}
}

func TestQueryInto_SharedSlicePresetUnchanged(t *testing.T) {
	shared := make([]string, 2, 8)
	copy(shared, []string{"a", "b"})
	before := slices.Clone(shared[:cap(shared)])

	dst := itemsQuery{Tags: shared}
	if err := QueryInto(queryRequest("tags=x&tags=y&tags=z"), &dst); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !slices.Equal(dst.Tags, []string{"x", "y", "z"}) {
		t.Errorf("Tags = %v, want [x y z]", dst.Tags)
	}
	if got := shared[:cap(shared)]; !slices.Equal(got, before) {
		t.Errorf("preset backing array changed: got %q, want %q", got, before)
	}
}

func TestQueryInto_KeepsPresetOnError(t *testing.T) {
	dst := itemsQuery{Take: 20}
	err := QueryInto(queryRequest("take=x"), &dst)

	var qe *QueryError
	if !errors.As(err, &qe) || qe.Key != "take" {
		t.Fatalf("got %v, want *QueryError for take", err)
	}
	if dst.Take != 20 {
		t.Errorf("Take = %d, want the preset 20", dst.Take)
	}
}

func TestQueryInto_UnmarshalerGetsPreset(t *testing.T) {
	dst := unmarshalPreset{U: "pre:"}
	if err := QueryInto(queryRequest("u=a&u=b"), &dst); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dst.U != "pre:A,B" {
		t.Errorf("U = %q, want %q", dst.U, "pre:A,B")
	}
}

func TestQueryInto_PointerTarget(t *testing.T) {
	t.Run("nil pointer allocated", func(t *testing.T) {
		var dst *page
		if err := QueryInto(queryRequest("take=5"), &dst); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dst == nil || *dst != (page{Take: 5}) {
			t.Errorf("dst = %+v, want &{Take:5}", dst)
		}
	})

	t.Run("existing pointer kept", func(t *testing.T) {
		preset := &page{Skip: 10, Take: 20}
		dst := preset
		if err := QueryInto(queryRequest("take=5"), &dst); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dst != preset || *dst != (page{Skip: 10, Take: 5}) {
			t.Errorf("dst = %p %+v, want %p {Skip:10 Take:5}", dst, dst, preset)
		}
	})
}

func TestQueryInto_Validates(t *testing.T) {
	dst := validatedQuery{Take: 50}
	if err := QueryInto(queryRequest(""), &dst); !errors.Is(err, errTakeTooLarge) {
		t.Errorf("preset that fails validation: got %v, want %v", err, errTakeTooLarge)
	}

	dst = validatedQuery{Take: 50}
	if err := QueryInto(queryRequest("take=5"), &dst); err != nil {
		t.Errorf("query fixes the preset: got %v, want nil", err)
	}
}

func TestQueryInto_NilDst(t *testing.T) {
	err := QueryInto[page](queryRequest("take=5"), nil)
	if err == nil || !strings.HasPrefix(err.Error(), "extract: QueryInto") {
		t.Errorf("got %v, want a plain error naming extract.QueryInto", err)
	}
}
