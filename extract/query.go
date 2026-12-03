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

// QueryError is a query parameter that does not parse. Unwrap returns the
// parse error.
type QueryError struct {
	Key string
	Err error
}

func (e *QueryError) Error() string {
	return "invalid query parameter " + strconv.Quote(e.Key)
}

func (e *QueryError) Unwrap() error {
	return e.Err
}

// Query decodes the URL query string into a T, then validates it like Body.
// T must be a struct or a pointer to a struct.
//
// A field reads the name in its `query` tag, else the name in its `json` tag,
// else its Go name. Keys match without regard to case, as in gorilla/schema,
// so case variants count as one repeated key. `query:"-"` skips a field, and
// so does `json:"-"` on a field with no `query` tag. Embedded struct fields
// are read as outer fields, even when the struct has a `json` name. The
// shallowest field wins a key, and at the same depth a `query` tag
// wins over a `json` tag, which wins over a Go name.
//
// Fields can be strings, bools, numbers, encoding.TextUnmarshaler types, and
// pointers and slices of these. A slice takes every value of a repeated key;
// other fields take the first. An empty value is treated as absent.
//
// A slice field can also split each value on a separator, set by a `sep`
// option in its `query` tag: `query:"status,sep=,"` reads status=a,b,
// status=a&status=b, and status=a,b&status=c as [a b c]. The option takes the
// rest of the tag, so it must come last, and its separator can be a comma.
// Values split after unescaping, so status=a%2Cb splits too, and a value
// cannot hold the separator. Empty parts are treated as absent, and parts are
// not trimmed. With an empty name, as in `query:",sep=,"`, the field reads its
// `json` name or Go name and still splits. The option is only read from the
// `query` tag.
//
// A QueryUnmarshaler field decodes itself.
//
// Errors:
//   - *QueryError for the first value that does not parse.
//   - The validation error, unchanged.
//   - A plain error when T cannot be decoded, such as a map or []byte field,
//     two fields with one key, or a sep option that is empty or on a field
//     that is not a slice of a supported type.
func Query[T any](r *http.Request) (T, error) {
	var v T
	err := QueryInto(r, &v)
	return v, err
}

// QueryInto is Query, but it decodes into dst and keeps the values dst
// already has, so a handler can preset defaults. A key that is absent or has
// only empty values leaves its field unchanged. A present key overwrites a
// single-value field, and its values replace a slice field rather than add to
// it. A QueryUnmarshaler field decodes onto its current value, as
// json.Unmarshaler does in BodyInto. When T is a pointer to a struct, a nil
// *dst gets a new struct. Validation runs on the result.
//
// A nil dst gives a plain error. See Query for the other errors.
func QueryInto[T any](r *http.Request, dst *T) error {
	if dst == nil {
		return errors.New("extract: QueryInto needs a non-nil dst")
	}

	rv := reflect.ValueOf(dst).Elem()
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			rv.Set(reflect.New(rv.Type().Elem()))
		}
		rv = rv.Elem()
	}

	plan, err := queryPlanFor(rv.Type())
	if err != nil {
		return err
	}

	if err := plan.decode(rv, r.URL.RawQuery); err != nil {
		return err
	}

	return validate(rv.Addr().Interface())
}

// QueryUnmarshaler is implemented by types that decode themselves from every
// value of their key, such as comma-separated lists or presence flags. Query
// prefers it over encoding.TextUnmarshaler.
//
// UnmarshalQuery gets the values in client order, including empty values. It
// is not called when the key is absent. An error becomes a *QueryError.
//
// A slice of a QueryUnmarshaler is not a valid field. A method promoted from
// an embedded field counts, as in encoding/json.
type QueryUnmarshaler interface {
	UnmarshalQuery(values []string) error
}

// A parseFunc parses s into dst, which is addressable.
type parseFunc func(dst reflect.Value, s string) error

type queryField struct {
	key   string
	index []int
	multi bool   // takes every value of its key
	sep   string // splits each value; only set on slice fields
	set   parseFunc
	// unmarshal is set for QueryUnmarshaler fields.
	unmarshal func(dst reflect.Value, vals []string) error
}

type queryPlan struct {
	fields []queryField
	byKey  map[string]int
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
	field queryField
	name  string // Go field name, for errors
	src   keySource
}

// At one embedding depth, the highest keySource wins a key.
type keySource int

const (
	keyFromGoName keySource = iota
	keyFromJSONTag
	keyFromQueryTag
)

type fieldTag struct {
	key    string
	src    keySource
	sep    string
	hasSep bool
	skip   bool
}

func readFieldTag(sf reflect.StructField) fieldTag {
	queryTag, hasQueryTag := sf.Tag.Lookup("query")
	name, sep, hasSep := parseQueryTag(queryTag)

	switch name {
	case "-":
		return fieldTag{skip: true}
	case "":
	default:
		return fieldTag{key: name, src: keyFromQueryTag, sep: sep, hasSep: hasSep}
	}

	switch jsonTag := sf.Tag.Get("json"); jsonTag {
	case "-":
		if !hasQueryTag {
			return fieldTag{skip: true}
		}
	default:
		if name, _, _ := strings.Cut(jsonTag, ","); name != "" {
			return fieldTag{key: name, src: keyFromJSONTag, sep: sep, hasSep: hasSep}
		}
	}

	return fieldTag{key: sf.Name, src: keyFromGoName, sep: sep, hasSep: hasSep}
}

const sepOption = "sep="

// parseQueryTag splits a query tag into its name and sep option. The sep
// option takes the rest of the tag, so `sep=,` and `sep=,;` keep their commas.
// Other options are ignored.
func parseQueryTag(tag string) (name, sep string, hasSep bool) {
	name, opts, _ := strings.Cut(tag, ",")
	for opts != "" {
		if rest, ok := strings.CutPrefix(opts, sepOption); ok {
			return name, rest, true
		}
		_, opts, _ = strings.Cut(opts, ",")
	}
	return name, "", false
}

// checkSep rejects a sep option that is empty or on a field that does not
// append each value, such as net.IP, a slice that decodes as one text value.
func checkSep(sep string, f queryField) error {
	switch {
	case sep == "":
		return errors.New("empty sep option")
	case f.unmarshal != nil:
		return errors.New("sep option on a QueryUnmarshaler")
	case !f.multi:
		return errors.New("sep option on a field that takes one value")
	default:
		return nil
	}
}

type embeddedStruct struct {
	typ   reflect.Type
	index []int
}

// planFields reads t one embedding depth at a time, like encoding/json, so a
// shallower field wins a key. Keys compare without regard to case, as decode
// matches them.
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

				tag := readFieldTag(sf)
				if tag.skip {
					continue
				}

				if sf.Anonymous && tag.src != keyFromQueryTag && isEmbeddedStruct(sf) {
					if tag.hasSep {
						return nil, fmt.Errorf("field %s: sep option on an embedded struct", sf.Name)
					}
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

				f, ok := fieldDecoder(sf.Type)
				if !ok {
					return nil, fmt.Errorf("field %s: unsupported type %s", sf.Name, sf.Type)
				}
				if tag.hasSep {
					if err := checkSep(tag.sep, f); err != nil {
						return nil, fmt.Errorf("field %s: %w", sf.Name, err)
					}
				}

				f.key, f.index, f.sep = tag.key, index, tag.sep
				cands = append(cands, queryCandidate{field: f, name: sf.Name, src: tag.src})
			}
		}

		won, err := resolveDepth(cands, taken)
		if err != nil {
			return nil, err
		}
		for _, f := range won {
			plan.byKey[f.key] = len(plan.fields)
			plan.fields = append(plan.fields, f)
		}

		level = next
	}

	return plan, nil
}

// resolveDepth picks the fields of one depth that get a key. At the same depth
// the field with the highest key source wins, and any other tie is an error.
func resolveDepth(cands []queryCandidate, taken map[string]bool) ([]queryField, error) {
	groups := map[string][]int{}
	var order []string
	for i, c := range cands {
		k := foldKey(c.field.key)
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

	slices.SortStableFunc(won, func(a, b queryField) int {
		return slices.Compare(a.index, b.index)
	})
	return won, nil
}

// ToLower alone misses EqualFold pairs such as U+017F and s.
func foldKey(k string) string {
	return strings.ToLower(strings.ToUpper(k))
}

func pickCandidate(cands []queryCandidate, group []int) (int, error) {
	if len(group) == 1 {
		return group[0], nil
	}

	var top []int
	for _, i := range group {
		switch {
		case len(top) == 0 || cands[i].src > cands[top[0]].src:
			top = []int{i}
		case cands[i].src == cands[top[0]].src:
			top = append(top, i)
		}
	}
	if len(top) == 1 {
		return top[0], nil
	}

	a, b := cands[top[0]], cands[top[1]]
	return 0, fmt.Errorf("fields %s and %s both read the key %q", a.name, b.name, a.field.key)
}

func appendIndex(index []int, i int) []int {
	out := make([]int, len(index)+1)
	copy(out, index)
	out[len(index)] = i
	return out
}

// isEmbeddedStruct reports whether Query reads an anonymous field's fields as
// its own. reflect cannot allocate an unexported embedded pointer, so it is
// skipped.
func isEmbeddedStruct(sf reflect.StructField) bool {
	t := sf.Type
	if t.Kind() == reflect.Pointer {
		if !sf.IsExported() {
			return false
		}
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct && !isTextUnmarshaler(t) && !isQueryUnmarshaler(t)
}

var queryUnmarshalerType = reflect.TypeOf((*QueryUnmarshaler)(nil)).Elem()

func isQueryUnmarshaler(t reflect.Type) bool {
	return reflect.PointerTo(t).Implements(queryUnmarshalerType)
}

func unmarshalQuery(dst reflect.Value, vals []string) error {
	return dst.Addr().Interface().(QueryUnmarshaler).UnmarshalQuery(vals)
}

func fieldDecoder(t reflect.Type) (queryField, bool) {
	if isQueryUnmarshaler(t) {
		return queryField{multi: true, unmarshal: unmarshalQuery}, true
	}

	if t.Kind() == reflect.Pointer && isQueryUnmarshaler(t.Elem()) {
		elem := t.Elem()
		return queryField{multi: true, unmarshal: func(dst reflect.Value, vals []string) error {
			ptr := reflect.New(elem)
			if err := unmarshalQuery(ptr.Elem(), vals); err != nil {
				return err
			}
			dst.Set(ptr)
			return nil
		}}, true
	}

	if t.Kind() == reflect.Slice && isQueryUnmarshaler(t.Elem()) {
		return queryField{}, false
	}

	set, multi, ok := fieldSetter(t)
	return queryField{multi: multi, set: set}, ok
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
		return func(dst reflect.Value, s string) error {
			ptr := reflect.New(elem)
			if err := parse(ptr.Elem(), s); err != nil {
				return err
			}
			dst.Set(ptr)
			return nil
		}, false, true

	case reflect.Slice:
		// []byte has no single query form: raw text, base64 or numbers.
		if t.Elem().Kind() == reflect.Uint8 {
			return nil, false, false
		}
		parse, ok := scalarParser(t.Elem())
		if !ok {
			return nil, false, false
		}
		return func(dst reflect.Value, s string) error {
			n := dst.Len()
			if n == dst.Cap() {
				// Query lists are short; start at 4 to skip growing via 1 and 2.
				dst.Grow(max(n, 4))
			}
			dst.SetLen(n + 1)
			if err := parse(dst.Index(n), s); err != nil {
				dst.SetLen(n)
				return err
			}
			return nil
		}, true, true

	default:
		return nil, false, false
	}
}

var textUnmarshaler = reflect.TypeOf((*encoding.TextUnmarshaler)(nil)).Elem()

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

var errNotFinite = errors.New("not a finite number")

func parseText(dst reflect.Value, s string) error {
	return dst.Addr().Interface().(encoding.TextUnmarshaler).UnmarshalText([]byte(s))
}

func parseString(dst reflect.Value, s string) error {
	dst.SetString(s)
	return nil
}

func parseBool(dst reflect.Value, s string) error {
	b, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	dst.SetBool(b)
	return nil
}

func parseInt(dst reflect.Value, s string) error {
	n, err := strconv.ParseInt(s, 10, dst.Type().Bits())
	if err != nil {
		return err
	}
	dst.SetInt(n)
	return nil
}

func parseUint(dst reflect.Value, s string) error {
	n, err := strconv.ParseUint(s, 10, dst.Type().Bits())
	if err != nil {
		return err
	}
	dst.SetUint(n)
	return nil
}

// parseFloat rejects NaN and Inf, which ParseFloat accepts.
func parseFloat(dst reflect.Value, s string) error {
	f, err := strconv.ParseFloat(s, dst.Type().Bits())
	if err != nil {
		return err
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return errNotFinite
	}
	dst.SetFloat(f)
	return nil
}

// decode splits rawQuery like url.ParseQuery, including skipping pairs with a
// semicolon or a bad escape, but sets fields directly instead of building a
// url.Values map.
func (p *queryPlan) decode(dst reflect.Value, rawQuery string) error {
	var seenBuf [64]bool
	seen := seenBuf[:]
	if len(p.fields) > len(seenBuf) {
		seen = make([]bool, len(p.fields))
	}

	// QueryUnmarshaler fields need all values at once, so they decode after
	// the loop.
	type collected struct {
		key  string
		vals []string
	}
	var pending map[int]*collected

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
		if !ok {
			continue
		}
		f := &p.fields[i]
		if seen[i] && !f.multi {
			continue
		}

		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			continue
		}

		if f.unmarshal != nil {
			if pending == nil {
				pending = map[int]*collected{}
			}
			c, ok := pending[i]
			if !ok {
				c = &collected{key: key}
				pending[i] = c
			}
			c.vals = append(c.vals, value)
			continue
		}

		if !f.multi {
			seen[i] = true
		}

		if f.sep == "" {
			if err := p.setValue(dst, i, seen, value); err != nil {
				return &QueryError{Key: key, Err: err}
			}
			continue
		}
		for part := range strings.SplitSeq(value, f.sep) {
			if err := p.setValue(dst, i, seen, part); err != nil {
				return &QueryError{Key: key, Err: err}
			}
		}
	}

	if len(pending) == 0 {
		return nil
	}

	order := make([]int, 0, len(pending))
	for i := range pending {
		order = append(order, i)
	}
	slices.Sort(order)

	for _, i := range order {
		f, c := &p.fields[i], pending[i]
		if err := f.unmarshal(fieldByIndexAlloc(dst, f.index), c.vals); err != nil {
			return &QueryError{Key: c.key, Err: err}
		}
	}

	return nil
}

// setValue sets field i from one value. An empty value is absent. The first
// value a multi field takes clears what the field held, so values replace a
// preset slice rather than add to it.
func (p *queryPlan) setValue(dst reflect.Value, i int, seen []bool, value string) error {
	if value == "" {
		return nil
	}

	f := &p.fields[i]
	fv := fieldByIndexAlloc(dst, f.index)
	if f.multi && !seen[i] {
		seen[i] = true
		fv.SetZero()
	}
	return f.set(fv, value)
}

func (p *queryPlan) fieldIndex(key string) (int, bool) {
	if i, ok := p.byKey[key]; ok {
		return i, true
	}
	for i := range p.fields {
		if strings.EqualFold(key, p.fields[i].key) {
			return i, true
		}
	}
	return 0, false
}

// fieldByIndexAlloc is reflect.Value.FieldByIndex, but it allocates nil
// embedded pointers instead of panicking.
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
