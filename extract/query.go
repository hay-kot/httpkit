package extract

import (
	"encoding"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Query decodes the URL query string of r into a T and validates it the same
// way as Body: the SetValidator function first, then T's Validate method.
//
// T must be a struct or a pointer to a struct. Each exported field reads the
// key in its `query` tag, or its Go name when it has no tag. A key from a tag
// must match exactly. A Go name matches without regard to case, so the field
// StartTime reads ?startTime=. The tag `query:"-"` skips a field. The fields
// of an embedded struct are read as fields of the outer struct. As with Go
// field promotion, the shallower field wins when two fields share a key, here
// compared without regard to case. At the same depth a tagged field wins over
// an untagged one, and two tagged fields with one key make T invalid.
//
// A field can be a string, bool, integer or float, a type that implements
// encoding.TextUnmarshaler (such as time.Time or netip.Addr), or a pointer or
// slice of one of these. A slice takes every value of a repeated key
// (?tag=a&tag=b). Values are not split on commas. Other fields take the first
// value of their key.
//
// An empty value, such as ?id=, counts as no value: the field keeps its zero
// value and UnmarshalText is not called. Keys that match no field are ignored.
//
// Errors:
//   - FieldErrors when values do not parse into their fields, with one entry
//     for each field, in field order. Field is the key as the client sent it.
//   - The validator's error, unchanged, when validation fails.
//   - A plain error when T is not a struct or has a field of a type Query
//     cannot decode, such as a map or []byte, or two fields that read the
//     same key. That is a bug in T, not in the request.
func Query[T any](r *http.Request) (T, error) {
	var v T

	rv := reflect.ValueOf(&v).Elem()
	if rv.Kind() == reflect.Pointer {
		rv.Set(reflect.New(rv.Type().Elem()))
		rv = rv.Elem()
	}

	plan, err := queryPlanFor(rv.Type())
	if err != nil {
		return v, err
	}

	if err := plan.decode(rv, r.URL.RawQuery); err != nil {
		return v, err
	}

	return v, validate(&v)
}

// A parseFunc parses s into dst, which is addressable. It returns the message
// for a FieldError, or "" on success.
type parseFunc func(dst reflect.Value, s string) string

type queryField struct {
	key string
	// fold is set for keys that come from a Go name, which match without
	// regard to case.
	fold  bool
	index []int
	// multi fields take every value of their key. Other fields take the
	// first value only.
	multi bool
	set   parseFunc
}

type queryPlan struct {
	fields []queryField
	byKey  map[string]int
	folded []int
}

var queryPlans sync.Map // reflect.Type -> queryPlanResult

type queryPlanResult struct {
	plan *queryPlan
	err  error
}

func queryPlanFor(t reflect.Type) (*queryPlan, error) {
	if cached, ok := queryPlans.Load(t); ok {
		res := cached.(queryPlanResult)
		return res.plan, res.err
	}

	plan, err := buildQueryPlan(t)
	queryPlans.Store(t, queryPlanResult{plan: plan, err: err})
	return plan, err
}

func buildQueryPlan(t reflect.Type) (*queryPlan, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("extract: Query needs a struct type, got %s", t)
	}

	plan, err := planFields(t)
	if err != nil {
		return nil, fmt.Errorf("extract: Query type %s: %w", t, err)
	}
	return plan, nil
}

type queryCandidate struct {
	field  queryField
	name   string // Go field name, for errors
	tagged bool
}

type embeddedStruct struct {
	typ   reflect.Type
	index []int
}

// planFields reads the fields of t one embedding depth at a time, the way
// encoding/json does, so a shallower field always wins a key over a deeper
// one. Keys compare without regard to case here, because an untagged field
// matches any case of its name.
func planFields(t reflect.Type) (*queryPlan, error) {
	plan := &queryPlan{byKey: map[string]int{}}
	taken := map[string]bool{}
	visited := map[reflect.Type]bool{t: true}
	level := []embeddedStruct{{typ: t}}

	for len(level) > 0 {
		var next []embeddedStruct
		var cands []queryCandidate

		for _, e := range level {
			for i := 0; i < e.typ.NumField(); i++ {
				sf := e.typ.Field(i)
				index := appendIndex(e.index, i)

				tag, tagged := sf.Tag.Lookup("query")
				name, _, _ := strings.Cut(tag, ",")
				if name == "-" {
					continue
				}

				if sf.Anonymous && name == "" && isEmbeddedStruct(sf) {
					et := sf.Type
					if et.Kind() == reflect.Pointer {
						et = et.Elem()
					}
					if !visited[et] {
						visited[et] = true
						next = append(next, embeddedStruct{typ: et, index: index})
					}
					continue
				}

				if !sf.IsExported() {
					continue
				}

				set, multi, ok := fieldSetter(sf.Type)
				if !ok {
					return nil, fmt.Errorf("field %s: unsupported type %s", sf.Name, sf.Type)
				}

				fold := !tagged || name == ""
				if fold {
					name = sf.Name
				}
				cands = append(cands, queryCandidate{
					field:  queryField{key: name, fold: fold, index: index, multi: multi, set: set},
					name:   sf.Name,
					tagged: !fold,
				})
			}
		}

		won, err := resolveDepth(cands, taken)
		if err != nil {
			return nil, err
		}
		for _, f := range won {
			plan.byKey[f.key] = len(plan.fields)
			if f.fold {
				plan.folded = append(plan.folded, len(plan.fields))
			}
			plan.fields = append(plan.fields, f)
		}

		level = next
	}

	return plan, nil
}

// resolveDepth picks the fields of one depth that get a key. A key a shallower
// depth took stays taken. Between fields of the same depth, a tagged field
// wins over untagged ones; any other tie is an error in the type.
func resolveDepth(cands []queryCandidate, taken map[string]bool) ([]queryField, error) {
	groups := map[string][]int{}
	var order []string
	for i, c := range cands {
		k := strings.ToLower(c.field.key)
		if taken[k] {
			continue
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], i)
	}

	won := make([]queryField, 0, len(order))
	for _, k := range order {
		winner, err := pickCandidate(cands, groups[k])
		if err != nil {
			return nil, err
		}
		taken[k] = true
		won = append(won, cands[winner].field)
	}

	// Keep declaration order, which is the order of FieldErrors.
	slices.SortStableFunc(won, func(a, b queryField) int {
		return slices.Compare(a.index, b.index)
	})
	return won, nil
}

func pickCandidate(cands []queryCandidate, group []int) (int, error) {
	if len(group) == 1 {
		return group[0], nil
	}

	var tagged []int
	for _, i := range group {
		if cands[i].tagged {
			tagged = append(tagged, i)
		}
	}
	if len(tagged) == 1 {
		return tagged[0], nil
	}

	a, b := cands[group[0]], cands[group[1]]
	return 0, fmt.Errorf("fields %s and %s both read the key %q", a.name, b.name, a.field.key)
}

func appendIndex(index []int, i int) []int {
	out := make([]int, len(index)+1)
	copy(out, index)
	out[len(index)] = i
	return out
}

// isEmbeddedStruct reports whether an anonymous field is a struct whose fields
// Query reads as its own. A struct that decodes from text, such as an embedded
// time.Time, is a normal field. An unexported embedded pointer is skipped,
// because reflect cannot allocate it.
func isEmbeddedStruct(sf reflect.StructField) bool {
	t := sf.Type
	if t.Kind() == reflect.Pointer {
		if !sf.IsExported() {
			return false
		}
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct && !isTextUnmarshaler(t)
}

func fieldSetter(t reflect.Type) (set parseFunc, multi, ok bool) {
	if parse, ok := scalarParser(t); ok {
		return parse, false, true
	}

	switch t.Kind() {
	case reflect.Pointer:
		elem := t.Elem()
		parse, ok := scalarParser(elem)
		if !ok {
			return nil, false, false
		}
		return func(dst reflect.Value, s string) string {
			ptr := reflect.New(elem)
			if msg := parse(ptr.Elem(), s); msg != "" {
				return msg
			}
			dst.Set(ptr)
			return ""
		}, false, true

	case reflect.Slice:
		// A []byte has no single obvious query form (raw text, base64 or a
		// list of numbers), so Query rejects it rather than pick one.
		if t.Elem().Kind() == reflect.Uint8 {
			return nil, false, false
		}
		parse, ok := scalarParser(t.Elem())
		if !ok {
			return nil, false, false
		}
		return func(dst reflect.Value, s string) string {
			n := dst.Len()
			if n == dst.Cap() {
				// Lists in a query string are short, so start at 4 instead of
				// growing through 1 and 2.
				dst.Grow(max(n, 4))
			}
			dst.SetLen(n + 1)
			if msg := parse(dst.Index(n), s); msg != "" {
				dst.SetLen(n)
				return msg
			}
			return ""
		}, true, true

	default:
		return nil, false, false
	}
}

func isTextUnmarshaler(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(textUnmarshaler)
}

func scalarParser(t reflect.Type) (parseFunc, bool) {
	if isTextUnmarshaler(t) {
		return parseText, true
	}

	switch t.Kind() {
	case reflect.String:
		return parseString, true
	case reflect.Bool:
		return parseBool, true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return parseInt, true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return parseUint, true
	case reflect.Float32, reflect.Float64:
		return parseFloat, true
	default:
		return nil, false
	}
}

const (
	msgInvalid     = "invalid value"
	msgBool        = "must be true or false"
	msgWhole       = "must be a whole number"
	msgWholeRange  = "must be a whole number in range"
	msgNumber      = "must be a number"
	msgNumberRange = "must be a number in range"
)

func parseText(dst reflect.Value, s string) string {
	u := dst.Addr().Interface().(encoding.TextUnmarshaler)
	if err := u.UnmarshalText([]byte(s)); err != nil {
		return msgInvalid
	}
	return ""
}

func parseString(dst reflect.Value, s string) string {
	dst.SetString(s)
	return ""
}

func parseBool(dst reflect.Value, s string) string {
	b, err := strconv.ParseBool(s)
	if err != nil {
		return msgBool
	}
	dst.SetBool(b)
	return ""
}

func parseInt(dst reflect.Value, s string) string {
	n, err := strconv.ParseInt(s, 10, dst.Type().Bits())
	if err != nil {
		return wholeMessage(err)
	}
	dst.SetInt(n)
	return ""
}

func parseUint(dst reflect.Value, s string) string {
	n, err := strconv.ParseUint(s, 10, dst.Type().Bits())
	if err != nil {
		return wholeMessage(err)
	}
	dst.SetUint(n)
	return ""
}

func wholeMessage(err error) string {
	if errors.Is(err, strconv.ErrRange) {
		return msgWholeRange
	}
	return msgWhole
}

func parseFloat(dst reflect.Value, s string) string {
	f, err := strconv.ParseFloat(s, dst.Type().Bits())
	if errors.Is(err, strconv.ErrRange) {
		return msgNumberRange
	}
	// ParseFloat accepts "NaN" and "Inf", which are not numbers a client means
	// to send and break comparisons in validators.
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return msgNumber
	}
	dst.SetFloat(f)
	return ""
}

// decode splits and unescapes rawQuery the same way as url.ParseQuery, but
// sends each pair straight to its field instead of building a url.Values map.
// Pairs that url.ParseQuery rejects, with a semicolon or a bad escape, are
// skipped, as r.URL.Query does.
func (p *queryPlan) decode(dst reflect.Value, rawQuery string) error {
	// done marks fields that take no more values: a single-value field after
	// its first value, or any field after an error.
	var doneBuf [64]bool
	done := doneBuf[:]
	if len(p.fields) > len(doneBuf) {
		done = make([]bool, len(p.fields))
	}

	type fieldErr struct {
		field int
		err   FieldError
	}
	var errs []fieldErr
	for rawQuery != "" {
		var pair string
		pair, rawQuery, _ = strings.Cut(rawQuery, "&")
		if pair == "" || strings.Contains(pair, ";") {
			continue
		}

		rawKey, rawValue, _ := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			continue
		}

		i, ok := p.fieldIndex(key)
		if !ok || done[i] {
			continue
		}

		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			continue
		}

		f := &p.fields[i]
		if !f.multi {
			done[i] = true
		}
		if value == "" {
			continue
		}

		if msg := f.set(fieldByIndexAlloc(dst, f.index), value); msg != "" {
			done[i] = true
			// The key as sent, so an untagged field reports the case the
			// client used rather than the Go name.
			errs = append(errs, fieldErr{field: i, err: FieldError{Field: key, Message: msg}})
		}
	}

	if len(errs) == 0 {
		return nil
	}

	slices.SortFunc(errs, func(a, b fieldErr) int { return a.field - b.field })
	out := make(FieldErrors, len(errs))
	for i, e := range errs {
		out[i] = e.err
	}
	return out
}

func (p *queryPlan) fieldIndex(key string) (int, bool) {
	if i, ok := p.byKey[key]; ok {
		return i, true
	}
	for _, i := range p.folded {
		if strings.EqualFold(key, p.fields[i].key) {
			return i, true
		}
	}
	return 0, false
}

// fieldByIndexAlloc is reflect.Value.FieldByIndex, but it allocates nil
// embedded struct pointers on the way down instead of panicking.
func fieldByIndexAlloc(v reflect.Value, index []int) reflect.Value {
	for i, x := range index {
		if i > 0 && v.Kind() == reflect.Pointer {
			if v.IsNil() {
				v.Set(reflect.New(v.Type().Elem()))
			}
			v = v.Elem()
		}
		v = v.Field(x)
	}
	return v
}
