package protoconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// The REST bridge: a module whose REST views (the oapi-codegen types of api/<m>.yaml) already hold
// all of an answer's logic serves its lifeholder.<m>.v1 messages from the same view instead of a
// second, hand-written copy of it (ARCH-V2 §7.2: both APIs answer from one view while both run).
// It relies on the conventions of those messages: field names are the REST JSON names, an enum
// value is the REST string as its short name, Money is the REST decimal string with a currency
// the caller names, an instant is RFC 3339 and a date a plain string. This is the inverse of the
// REST shape the contract tests compare (rpctest.RESTShape).

// FromREST fills msg from view, a REST API value as encoding/json writes it. currency is the
// currency of every Money field (the REST API writes amounts as bare decimals). A field the
// message does not have is an error, never dropped: a view and its message cannot drift apart
// silently. A JSON null and an empty enum string leave the field unset.
func FromREST(view any, msg proto.Message, currency string) error {
	b, err := json.Marshal(view)
	if err != nil {
		return fmt.Errorf("protoconv: view: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("protoconv: view: %w", err)
	}
	v = fromREST(v, msg.ProtoReflect().Descriptor(), currency)
	if b, err = json.Marshal(v); err != nil {
		return fmt.Errorf("protoconv: view: %w", err)
	}
	if err := (protojson.UnmarshalOptions{}).Unmarshal(b, msg); err != nil {
		return fmt.Errorf("protoconv: %s from its REST view: %w", msg.ProtoReflect().Descriptor().FullName(), err)
	}
	return nil
}

// ToREST fills dsts, the parts of a REST request (an oapi-codegen body, its query parameters),
// from msg: the fields msg sets, in the REST shape (enum values as their short names, Money as its
// amount, 64-bit integers as numbers). Every field msg sets must land somewhere: a top-level field
// in path (the request's path values, which the caller reads itself) or a field one of dsts has,
// at every depth. Anything else is an error, never dropped, so a request message and its REST
// operation cannot drift apart silently (a mutation would lose what the client sent).
func ToREST(msg proto.Message, path []string, dsts ...any) error {
	b, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(msg)
	if err != nil {
		return fmt.Errorf("protoconv: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("protoconv: %w", err)
	}
	v = toREST(v, msg.ProtoReflect().Descriptor())
	if obj, ok := v.(map[string]any); ok {
		var unknown []string
		for key, val := range obj {
			if slices.Contains(path, key) {
				continue
			}
			found := false
			for _, d := range dsts {
				if ft, ok := jsonField(reflect.TypeOf(d), key); ok {
					found = true
					unknownFields(val, ft, key+".", &unknown)
					break
				}
			}
			if !found {
				unknown = append(unknown, key)
			}
		}
		if len(unknown) > 0 {
			slices.Sort(unknown)
			return fmt.Errorf("protoconv: %s: the REST request has no field %s", msg.ProtoReflect().Descriptor().FullName(),
				strings.Join(unknown, ", "))
		}
	}
	if b, err = json.Marshal(v); err != nil {
		return fmt.Errorf("protoconv: %w", err)
	}
	for _, d := range dsts {
		if err := json.Unmarshal(b, d); err != nil {
			return err
		}
	}
	return nil
}

var unmarshaler = reflect.TypeFor[json.Unmarshaler]()

// jsonField is the type of t's field that encoding/json decodes key into (t a struct or a pointer
// to one; embedded structs are flattened, names match case-insensitively as encoding/json does).
func jsonField(t reflect.Type, key string) (reflect.Type, bool) {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, false
	}
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "-" && tag == "-" || !f.IsExported() && !f.Anonymous {
			continue
		}
		if f.Anonymous && name == "" {
			if ft, ok := jsonField(f.Type, key); ok {
				return ft, true
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		if strings.EqualFold(name, key) {
			return f.Type, true
		}
	}
	return nil, false
}

// unknownFields appends the paths in v (a decoded JSON value) that type t has no field for.
func unknownFields(v any, t reflect.Type, prefix string, out *[]string) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if reflect.PointerTo(t).Implements(unmarshaler) || t.Implements(unmarshaler) {
		return // a type with its own decoding (dates, ids, unions) takes what it takes
	}
	switch t.Kind() {
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return
		}
		for key, val := range obj {
			ft, ok := jsonField(t, key)
			if !ok {
				*out = append(*out, prefix+key)
				continue
			}
			unknownFields(val, ft, prefix+key+".", out)
		}
	case reflect.Map:
		if obj, ok := v.(map[string]any); ok {
			for key, val := range obj {
				unknownFields(val, t.Elem(), prefix+key+".", out)
			}
		}
	case reflect.Slice, reflect.Array:
		if l, ok := v.([]any); ok {
			for i, x := range l {
				unknownFields(x, t.Elem(), prefix+strconv.Itoa(i)+".", out)
			}
		}
	}
}

var moneyName = (&commonv1.Money{}).ProtoReflect().Descriptor().FullName()

// fromREST rewrites v, a REST value of a field of message type md, into protojson's form.
func fromREST(v any, md protoreflect.MessageDescriptor, currency string) any {
	if md.FullName() == moneyName {
		if s, ok := v.(string); ok {
			return map[string]any{"amount": s, "currency": currency}
		}
		return v
	}
	obj, ok := v.(map[string]any)
	if !ok || md.ParentFile().Package() == "google.protobuf" {
		return v
	}
	for key, val := range obj {
		fd := md.Fields().ByName(protoreflect.Name(key))
		if fd == nil {
			continue // protojson refuses it
		}
		if val == nil {
			delete(obj, key)
			continue
		}
		one := func(x any) (any, bool) {
			switch {
			case fd.Kind() == protoreflect.EnumKind:
				s, ok := x.(string)
				if !ok {
					return x, true
				}
				if s == "" {
					return nil, false
				}
				if n, ok := Parse(fd.Enum(), s); ok {
					return string(fd.Enum().Values().ByNumber(n).Name()), true
				}
				return x, true // protojson refuses it
			case fd.IsMap():
				if m, ok := x.(map[string]any); ok && fd.MapValue().Kind() == protoreflect.MessageKind {
					for k, e := range m {
						m[k] = fromREST(e, fd.MapValue().Message(), currency)
					}
				}
				return x, true
			case fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind:
				return fromREST(x, fd.Message(), currency), true
			}
			return x, true
		}
		if l, ok := val.([]any); ok && fd.IsList() {
			out := l[:0]
			for _, x := range l {
				if y, keep := one(x); keep {
					out = append(out, y)
				}
			}
			obj[key] = out
			continue
		}
		if y, keep := one(val); keep {
			obj[key] = y
		} else {
			delete(obj, key)
		}
	}
	return obj
}

// toREST rewrites v, protojson's form of a message of type md, into the REST shape.
func toREST(v any, md protoreflect.MessageDescriptor) any {
	if md.FullName() == moneyName {
		if m, ok := v.(map[string]any); ok {
			return m["amount"]
		}
		return v
	}
	obj, ok := v.(map[string]any)
	if !ok || md.ParentFile().Package() == "google.protobuf" {
		return v
	}
	for key, val := range obj {
		fd := md.Fields().ByName(protoreflect.Name(key))
		if fd == nil {
			continue
		}
		one := func(x any) any {
			switch fd.Kind() {
			case protoreflect.EnumKind:
				if s, ok := x.(string); ok {
					if ev := fd.Enum().Values().ByName(protoreflect.Name(s)); ev != nil {
						return ShortName(ev)
					}
				}
			case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
				if s, ok := x.(string); ok {
					if _, err := strconv.ParseInt(s, 10, 64); err == nil {
						return json.Number(s)
					}
				}
			case protoreflect.MessageKind, protoreflect.GroupKind:
				if fd.IsMap() {
					if m, ok := x.(map[string]any); ok && fd.MapValue().Kind() == protoreflect.MessageKind {
						for k, e := range m {
							m[k] = toREST(e, fd.MapValue().Message())
						}
					}
					return x
				}
				return toREST(x, fd.Message())
			}
			return x
		}
		if l, ok := val.([]any); ok && fd.IsList() {
			for i := range l {
				l[i] = one(l[i])
			}
			continue
		}
		obj[key] = one(val)
	}
	return obj
}
