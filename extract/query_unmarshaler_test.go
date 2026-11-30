package extract

import (
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// csvList splits every value on commas: ?tags=a,b&tags=c gives [a b c].
type csvList []string

func (l *csvList) UnmarshalQuery(values []string) error {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part != "" {
				*l = append(*l, part)
			}
		}
	}
	return nil
}

// presence is true when its key is sent with no value, as in ?archived.
type presence bool

func (p *presence) UnmarshalQuery(values []string) error {
	last := values[len(values)-1]
	if last == "" {
		*p = true
		return nil
	}
	b, err := strconv.ParseBool(last)
	*p = presence(b)
	return err
}

// both implements both interfaces, so the test can see which one Query uses.
type both string

func (b *both) UnmarshalText(text []byte) error {
	*b = both("text:" + string(text))
	return nil
}

func (b *both) UnmarshalQuery(values []string) error {
	*b = both("query:" + strings.Join(values, "|"))
	return nil
}

type limited []string

var errTooMany = errors.New("must have at most 2 values")

func (l *limited) UnmarshalQuery(values []string) error {
	if len(values) > 2 {
		return errTooMany
	}
	*l = values
	return nil
}

type failing struct{}

func (*failing) UnmarshalQuery([]string) error {
	return errors.New("db password is hunter2")
}

// Span is a struct that decodes itself, so it must not be flattened when
// embedded.
type Span struct {
	From, To int
}

func (s *Span) UnmarshalQuery(values []string) error {
	from, to, ok := strings.Cut(values[0], "-")
	if !ok {
		return errors.New("no dash")
	}
	var err error
	if s.From, err = strconv.Atoi(from); err != nil {
		return err
	}
	s.To, err = strconv.Atoi(to)
	return err
}

type unmarshalerQuery struct {
	Tags     csvList   `query:"tags"`
	Archived presence  `query:"archived"`
	Deleted  *presence `query:"deleted"`
	Mode     both      `query:"mode"`
	Range    Span      `query:"range"`
}

func TestQuery_QueryUnmarshaler(t *testing.T) {
	got, err := Query[unmarshalerQuery](queryRequest("tags=a,b&tags=&tags=c&archived&mode=x&mode=&range=1-5"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := unmarshalerQuery{
		Tags:     csvList{"a", "b", "c"},
		Archived: true,
		Mode:     "query:x|",
		Range:    Span{From: 1, To: 5},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestQuery_QueryUnmarshalerPointer(t *testing.T) {
	got, err := Query[unmarshalerQuery](queryRequest(""))
	if err != nil || got.Deleted != nil {
		t.Errorf("got %v, %v, want a nil pointer when the key is absent", got.Deleted, err)
	}

	got, err = Query[unmarshalerQuery](queryRequest("deleted=false"))
	if err != nil || got.Deleted == nil || *got.Deleted {
		t.Errorf("got %v, %v, want a pointer to false", got.Deleted, err)
	}
}

func TestQuery_QueryUnmarshalerEmbedded(t *testing.T) {
	type q struct {
		Span
	}

	got, err := Query[q](queryRequest("Span=2-3&From=9"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.From != 2 || got.To != 3 {
		t.Errorf("got %+v, want the embedded span decoded from its own key", got.Span)
	}
}

func TestQuery_QueryUnmarshalerErrors(t *testing.T) {
	type q struct {
		Items  limited  `query:"items"`
		Broken *failing `query:"broken"`
		Tags   csvList
	}

	// Collected fields decode in field order, so items fails first.
	_, err := Query[q](queryRequest("broken=1&items=a&items=b&items=c&TAGS=x"))
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Key != "items" || !errors.Is(err, errTooMany) {
		t.Errorf("got %v, want a *QueryError for items wrapping errTooMany", err)
	}
	if strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "at most") {
		t.Errorf("error text %q must not hold the UnmarshalQuery error", err.Error())
	}

	_, err = Query[q](queryRequest("broken=1"))
	if !errors.As(err, &qe) || qe.Key != "broken" {
		t.Errorf("got %v, want a *QueryError for broken", err)
	}
}

func TestQuery_QueryUnmarshalerErrorUsesSentKey(t *testing.T) {
	type q struct {
		Items limited
	}

	_, err := Query[q](queryRequest("ITEMS=a&items=b&Items=c"))
	var qe *QueryError
	if !errors.As(err, &qe) || qe.Key != "ITEMS" {
		t.Errorf("got %v, want the first key as sent, with values from every case", err)
	}
}

func TestQuery_SliceOfQueryUnmarshalerInvalid(t *testing.T) {
	type q struct {
		Flags []presence `query:"flags"`
	}

	if _, err := Query[q](queryRequest("")); err == nil {
		t.Error("got nil, want an error for a slice of a QueryUnmarshaler")
	}
}

// Holder gets UnmarshalQuery from Span through method promotion, so Query
// decodes it as one value and does not read Limit. This is the same rule as
// encoding/json, and the QueryUnmarshaler doc states it.
type Holder struct {
	Span
	Limit int
}

func TestQuery_PromotedQueryUnmarshaler(t *testing.T) {
	type q struct {
		Holder
	}

	got, err := Query[q](queryRequest("Holder=1-2&limit=5"))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.From != 1 || got.To != 2 || got.Limit != 0 {
		t.Errorf("got %+v, want Holder decoded through the promoted method only", got.Holder)
	}
}
