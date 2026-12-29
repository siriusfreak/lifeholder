package verify

import (
	"bytes"
	"encoding"
	"encoding/base64"
	"encoding/json"
	"io"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Bookkeeping are the field names Value leaves out of every struct: when a row was written says
// nothing about what the application computes from it, and an SQL backfill moves updated_at on
// every row it touches (ADR 0011 §2), which would hide the differences that matter.
var Bookkeeping = []string{"created_at", "updated_at"}

// maxDepth bounds the conversion; a value nested deeper is a cycle or a bug.
const maxDepth = 64

// Option adjusts Value.
type Option func(*converter)

// Omit leaves out the struct fields with these names (after naming, at any depth), in addition to
// Bookkeeping: personal details a snapshot does not need, such as e-mail addresses.
func Omit(names ...string) Option {
	return func(c *converter) {
		for _, n := range names {
			c.omit[n] = true
		}
	}
}

// Value converts v into the canonical tree a snapshot is made of: map[string]any, []any, string,
// json.Number, bool and nil. Structs become objects whose keys are the json tag names, or the
// field names in snake_case (UserID → user_id), with the exported fields only and embedded structs
// flattened as encoding/json does; time.Time becomes RFC 3339 in UTC (the zero time null),
// decimal.Decimal its shortest exact text (1.50 and 1.5 are both "1.5"), uuid.UUID its text, nil
// slices and maps empty ones. A value that marshals itself (json.Marshaler, encoding.TextMarshaler)
// is taken as it marshals. Value is idempotent: a tree it returned converts to itself.
func Value(v any, opts ...Option) any {
	c := &converter{omit: map[string]bool{}}
	for _, n := range Bookkeeping {
		c.omit[n] = true
	}
	for _, o := range opts {
		o(c)
	}
	rv := reflect.ValueOf(v)
	if rv.IsValid() && rv.Kind() != reflect.Pointer {
		// An addressable copy, so a field whose marshaler has a pointer receiver is reached.
		p := reflect.New(rv.Type())
		p.Elem().Set(rv)
		rv = p.Elem()
	}
	return c.conv(rv, 0)
}

type converter struct {
	omit map[string]bool
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

func (c *converter) conv(rv reflect.Value, depth int) any {
	if depth > maxDepth {
		return "verify: value nested too deep"
	}
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}
		if out, ok := c.special(rv, depth); ok {
			return out
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return nil
	}
	if out, ok := c.special(rv, depth); ok {
		return out
	}
	switch rv.Kind() {
	case reflect.Struct:
		obj := map[string]any{}
		c.fields(obj, rv, depth)
		return obj
	case reflect.Map:
		obj := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			obj[mapKey(iter.Key())] = c.conv(iter.Value(), depth+1)
		}
		return obj
	case reflect.Slice:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return base64.StdEncoding.EncodeToString(rv.Bytes())
		}
		fallthrough
	case reflect.Array:
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = c.conv(rv.Index(i), depth+1)
		}
		return out
	case reflect.String:
		return rv.String()
	case reflect.Bool:
		return rv.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return json.Number(strconv.FormatInt(rv.Int(), 10))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return json.Number(strconv.FormatUint(rv.Uint(), 10))
	case reflect.Float32, reflect.Float64:
		return float(rv.Float())
	}
	// Functions, channels, complex numbers: nothing a snapshot can hold.
	return nil
}

func float(f float64) any {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return json.Number(strconv.FormatFloat(f, 'g', -1, 64))
}

// special converts the types with a text of their own; ok is false for everything else.
func (c *converter) special(rv reflect.Value, depth int) (any, bool) {
	if !rv.CanInterface() {
		return nil, false
	}
	switch x := rv.Interface().(type) {
	case json.Number:
		return x, true
	case time.Time:
		if x.IsZero() {
			return nil, true
		}
		return x.UTC().Format(time.RFC3339Nano), true
	case decimal.Decimal:
		return x.String(), true
	case decimal.NullDecimal:
		if !x.Valid {
			return nil, true
		}
		return x.Decimal.String(), true
	case uuid.UUID:
		return x.String(), true
	case uuid.NullUUID:
		if !x.Valid {
			return nil, true
		}
		return x.UUID.String(), true
	case json.RawMessage:
		return c.decoded(x, depth), true
	}
	// A pointer counts only with a marshaler of its own (a pointer receiver): the value it points
	// to is converted next, so time.Time behind a pointer still becomes UTC above.
	t := rv.Type()
	if t.Kind() == reflect.Interface {
		return nil, false
	}
	has := func(m reflect.Type) bool {
		if t.Kind() == reflect.Pointer {
			return t.Implements(m) && !t.Elem().Implements(m)
		}
		return t.Implements(m)
	}
	target := rv
	addr := func(m reflect.Type) bool {
		if t.Kind() != reflect.Pointer && rv.CanAddr() && !t.Implements(m) && reflect.PointerTo(t).Implements(m) &&
			rv.Addr().CanInterface() {
			target = rv.Addr()
			return true
		}
		return false
	}
	switch {
	case has(jsonMarshaler) || addr(jsonMarshaler):
		b, err := target.Interface().(json.Marshaler).MarshalJSON()
		if err != nil {
			return "verify: " + err.Error(), true
		}
		return c.decoded(b, depth), true
	case has(textMarshaler) || addr(textMarshaler):
		b, err := target.Interface().(encoding.TextMarshaler).MarshalText()
		if err != nil {
			return "verify: " + err.Error(), true
		}
		return string(b), true
	}
	return nil, false
}

// decoded is a JSON text as a tree, or the text itself when it is no JSON.
func (c *converter) decoded(b []byte, depth int) any {
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	v, err := decode(bytes.NewReader(b))
	if err != nil {
		return string(b)
	}
	return c.conv(reflect.ValueOf(v), depth+1)
}

// fields puts rv's exported fields into obj; embedded structs first, so the outer fields win a
// clash as in encoding/json.
func (c *converter) fields(obj map[string]any, rv reflect.Value, depth int) {
	t := rv.Type()
	var own []int
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Anonymous && f.Tag.Get("json") == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Struct && !isSpecial(ft) {
				fv := rv.Field(i)
				if fv.Kind() == reflect.Pointer {
					if fv.IsNil() {
						continue
					}
					fv = fv.Elem()
				}
				c.fields(obj, fv, depth)
				continue
			}
		}
		own = append(own, i)
	}
	for _, i := range own {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		switch f.Type.Kind() {
		case reflect.Func, reflect.Chan, reflect.UnsafePointer, reflect.Complex64, reflect.Complex128:
			continue
		}
		name := fieldName(f)
		if name == "" || c.omit[name] {
			continue
		}
		obj[name] = c.conv(rv.Field(i), depth+1)
	}
}

// isSpecial reports whether t converts as a whole (special), not field by field.
func isSpecial(t reflect.Type) bool {
	switch t {
	case reflect.TypeFor[time.Time](), reflect.TypeFor[decimal.Decimal](), reflect.TypeFor[decimal.NullDecimal](),
		reflect.TypeFor[uuid.NullUUID]():
		return true
	}
	return t.Implements(jsonMarshaler) || t.Implements(textMarshaler) ||
		reflect.PointerTo(t).Implements(jsonMarshaler) || reflect.PointerTo(t).Implements(textMarshaler)
}

// fieldName is the json tag's name, "" for `json:"-"`, else the Go name in snake_case.
func fieldName(f reflect.StructField) string {
	if tag, ok := f.Tag.Lookup("json"); ok {
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" && !strings.Contains(tag, ",") {
			return ""
		}
		if name != "" {
			return name
		}
	}
	return snake(f.Name)
}

// snake turns a Go identifier into snake_case: UserID → user_id, HTTPAddr → http_addr,
// ZvE → zv_e, Credit35a → credit35a.
func snake(s string) string {
	rs := []rune(s)
	var b strings.Builder
	for i, r := range rs {
		if unicode.IsUpper(r) {
			prevLower := i > 0 && (unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1]))
			acronymEnd := i > 0 && unicode.IsUpper(rs[i-1]) && i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if prevLower || acronymEnd {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// mapKey is a map key as text.
func mapKey(k reflect.Value) string {
	for k.Kind() == reflect.Interface || k.Kind() == reflect.Pointer {
		if k.IsNil() {
			return "null"
		}
		k = k.Elem()
	}
	if k.CanInterface() {
		if tm, ok := k.Interface().(encoding.TextMarshaler); ok {
			if b, err := tm.MarshalText(); err == nil {
				return string(b)
			}
		}
	}
	switch k.Kind() {
	case reflect.String:
		return k.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return strconv.FormatUint(k.Uint(), 10)
	case reflect.Bool:
		return strconv.FormatBool(k.Bool())
	}
	if k.CanInterface() {
		b, err := json.Marshal(k.Interface())
		if err == nil {
			return string(b)
		}
	}
	return k.Type().String()
}

// Encode writes v (a tree Value returned) as canonical JSON: object keys sorted, two-space
// indentation, no HTML escaping, one trailing newline. Two equal trees encode to the same bytes.
func Encode(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(Value(v))
}

// decode reads one JSON document as a tree: numbers stay json.Number, so nothing is rounded.
func decode(r io.Reader) (any, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errTrailing
	}
	return v, nil
}
