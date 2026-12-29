package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// The JSON Schemas of a tool (ARCH-V2 §3.2 p.2). They describe what agenttools.DecodeArgs accepts
// and EncodeResult writes, in the conventions of the tools the MCP golden pins:
//
//   - properties by proto field name (snake_case), descriptions from the fields' leading comments;
//   - enums as strings of their short names (mine, not LIST_SCOPE_MINE), without the zero value in
//     arguments ("" stands for it in results);
//   - in arguments: additionalProperties false (DecodeArgs parses strictly), buf.validate required
//     → "required", length, pattern, range and item rules as JSON Schema keywords, hidden fields left
//     out; lists, maps and messages also accept null ("type": ["null", ...]), as protojson does;
//   - 64-bit integers are numbers in arguments and strings in results (protojson writes them so);
//   - well-known types by their JSON form (Timestamp: a date-time string, Struct: an object, Value:
//     anything).
//
// Oneofs and recursive messages are refused in arguments until a tool needs them.

type schemaMode int

const (
	modeInput schemaMode = iota
	modeOutput
)

type schemaBuilder struct {
	mode  schemaMode
	stack []protoreflect.FullName
}

// schemaJSON is the schema of m as indented JSON with sorted keys.
func schemaJSON(m *protogen.Message, mode schemaMode) (string, error) {
	b := &schemaBuilder{mode: mode}
	s, err := b.message(m)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // descriptions say task:<id>
	enc.SetIndent("", "  ")
	if err := enc.Encode(s); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

type object = map[string]any

func (b *schemaBuilder) message(m *protogen.Message) (object, error) {
	if s, ok := wellKnown(m.Desc.FullName()); ok {
		return s, nil
	}
	if slices.Contains(b.stack, m.Desc.FullName()) {
		return nil, fmt.Errorf("%s is recursive: tool messages must not be", m.Desc.FullName())
	}
	b.stack = append(b.stack, m.Desc.FullName())
	defer func() { b.stack = b.stack[:len(b.stack)-1] }()

	s := object{"type": "object"}
	props := object{}
	var required []string
	for _, f := range m.Fields {
		if b.mode == modeInput {
			if isHidden(f) {
				continue
			}
			if f.Oneof != nil && !f.Oneof.Desc.IsSynthetic() {
				return nil, fmt.Errorf("%s: oneof %s in tool arguments is not supported yet", m.Desc.FullName(), f.Oneof.Desc.Name())
			}
		}
		fs, req, err := b.field(f)
		if err != nil {
			return nil, err
		}
		props[string(f.Desc.Name())] = fs
		if req {
			required = append(required, string(f.Desc.Name()))
		}
	}
	if len(props) > 0 {
		s["properties"] = props
	}
	if b.mode == modeInput {
		s["additionalProperties"] = false
		if len(required) > 0 {
			s["required"] = required
		}
	}
	return s, nil
}

func (b *schemaBuilder) field(f *protogen.Field) (object, bool, error) {
	var s object
	var err error
	switch {
	case f.Desc.IsMap():
		var v object
		if v, err = b.single(f.Message.Fields[1]); err == nil {
			s = object{"type": b.nullable("object"), "additionalProperties": v}
		}
	case f.Desc.IsList():
		var item object
		if item, err = b.single(f); err == nil {
			s = object{"type": b.nullable("array"), "items": item}
		}
	default:
		s, err = b.single(f)
		if err == nil && f.Desc.Kind() == protoreflect.MessageKind {
			if t, ok := s["type"].(string); ok {
				s = cloneObject(s)
				s["type"] = b.nullable(t)
			}
		}
	}
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", f.Desc.FullName(), err)
	}
	required := false
	if b.mode == modeInput {
		if required, err = applyRules(s, f); err != nil {
			return nil, false, fmt.Errorf("%s: %w", f.Desc.FullName(), err)
		}
	}
	if d := comment(f.Comments.Leading); d != "" {
		s["description"] = d
	}
	return s, required, nil
}

func (b *schemaBuilder) nullable(t string) any {
	if b.mode == modeInput {
		return []any{"null", t}
	}
	return t
}

// single is the schema of one value of f (an element of a list, a map's value).
func (b *schemaBuilder) single(f *protogen.Field) (object, error) {
	switch f.Desc.Kind() {
	case protoreflect.BoolKind:
		return object{"type": "boolean"}, nil
	case protoreflect.StringKind:
		return object{"type": "string"}, nil
	case protoreflect.BytesKind:
		return object{"type": "string", "contentEncoding": "base64"}, nil
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind, protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return object{"type": "integer"}, nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind, protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		if b.mode == modeOutput {
			return object{"type": "string"}, nil
		}
		return object{"type": "integer"}, nil
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return object{"type": "number"}, nil
	case protoreflect.EnumKind:
		return object{"type": "string", "enum": enumValues(f.Enum, b.mode == modeOutput)}, nil
	case protoreflect.MessageKind:
		return b.message(f.Message)
	}
	return nil, fmt.Errorf("field kind %v is not supported in tools", f.Desc.Kind())
}

// enumValues are the short names of e's values ("mine" for LIST_SCOPE_MINE), without the zero
// value, which results write as "" (withZero).
func enumValues(e *protogen.Enum, withZero bool) []any {
	var out []any
	if withZero {
		out = append(out, "")
	}
	for _, v := range e.Values {
		if v.Desc.Number() != 0 {
			out = append(out, protoconv.ShortName(v.Desc))
		}
	}
	return out
}

func wellKnown(name protoreflect.FullName) (object, bool) {
	switch name {
	case "google.protobuf.Timestamp":
		return object{"type": "string", "format": "date-time"}, true
	case "google.protobuf.Duration", "google.protobuf.FieldMask":
		return object{"type": "string"}, true
	case "google.protobuf.Struct":
		return object{"type": "object"}, true
	case "google.protobuf.ListValue":
		return object{"type": "array"}, true
	case "google.protobuf.Value":
		return object{}, true
	case "google.protobuf.StringValue", "google.protobuf.BytesValue", "google.protobuf.Int64Value", "google.protobuf.UInt64Value":
		return object{"type": "string"}, true
	case "google.protobuf.BoolValue":
		return object{"type": "boolean"}, true
	case "google.protobuf.Int32Value", "google.protobuf.UInt32Value":
		return object{"type": "integer"}, true
	case "google.protobuf.FloatValue", "google.protobuf.DoubleValue":
		return object{"type": "number"}, true
	}
	return nil, false
}

func isHidden(f *protogen.Field) bool {
	o, ok := proto.GetExtension(f.Desc.Options(), agentv1.E_Field).(*agentv1.Field)
	return ok && o.GetHidden()
}

// applyRules adds f's buf.validate rules that JSON Schema can say to s; the rest (CEL) only the
// server checks. It reports whether the field is required.
func applyRules(s object, f *protogen.Field) (bool, error) {
	rules, ok := proto.GetExtension(f.Desc.Options(), validatepb.E_Field).(*validatepb.FieldRules)
	if !ok || rules == nil {
		return false, nil
	}
	rm := rules.ProtoReflect()
	which := rm.WhichOneof(rm.Descriptor().Oneofs().ByName("type"))
	if which == nil {
		return rules.GetRequired(), nil
	}
	sub := rm.Get(which).Message()
	switch which.Name() {
	case "repeated":
		setInt(s, sub, "min_items", "minItems")
		setInt(s, sub, "max_items", "maxItems")
		if v, ok := get(sub, "unique"); ok && v.Bool() {
			s["uniqueItems"] = true
		}
		if v, ok := get(sub, "items"); ok {
			if item, ok := s["items"].(object); ok {
				applyScalarRules(item, v.Message(), f)
			}
		}
	case "map":
		setInt(s, sub, "min_pairs", "minProperties")
		setInt(s, sub, "max_pairs", "maxProperties")
		if v, ok := get(sub, "values"); ok {
			if val, ok := s["additionalProperties"].(object); ok {
				applyScalarRules(val, v.Message(), f.Message.Fields[1])
			}
		}
	default:
		applyScalarRules(s, rm, f)
	}
	return rules.GetRequired(), nil
}

// applyScalarRules applies the rules of one value (fr is a buf.validate.FieldRules).
func applyScalarRules(s object, fr protoreflect.Message, f *protogen.Field) {
	which := fr.WhichOneof(fr.Descriptor().Oneofs().ByName("type"))
	if which == nil {
		return
	}
	sub := fr.Get(which).Message()
	switch which.Name() {
	case "string":
		setInt(s, sub, "min_len", "minLength")
		setInt(s, sub, "max_len", "maxLength")
		if v, ok := get(sub, "len"); ok {
			s["minLength"], s["maxLength"] = v.Uint(), v.Uint()
		}
		if v, ok := get(sub, "pattern"); ok {
			s["pattern"] = v.String()
		}
		for name, format := range map[protoreflect.Name]string{"uuid": "uuid", "email": "email", "uri": "uri", "hostname": "hostname"} {
			if v, ok := get(sub, name); ok && v.Bool() {
				s["format"] = format
			}
		}
		if r, ok := sub.Interface().(*validatepb.StringRules); ok {
			if on, _ := proto.GetExtension(r, commonv1.E_IsoDate).(bool); on {
				s["format"] = "date"
			}
			if on, _ := proto.GetExtension(r, commonv1.E_IsoMonth).(bool); on {
				s["pattern"] = "^[0-9]{4}-(0[1-9]|1[0-2])$"
			}
		}
		setList(s, sub, "in", "enum")
		setScalar(s, sub, "const", "const")
	case "enum":
		if f.Enum == nil {
			return
		}
		if v, ok := get(sub, "in"); ok {
			s["enum"] = enumIn(f.Enum, v.List(), true)
		}
		if v, ok := get(sub, "not_in"); ok {
			s["enum"] = enumIn(f.Enum, v.List(), false)
		}
	case "bool":
		setScalar(s, sub, "const", "const")
	default: // the numeric kinds share field names
		for from, to := range map[protoreflect.Name]string{"gt": "exclusiveMinimum", "gte": "minimum", "lt": "exclusiveMaximum", "lte": "maximum", "const": "const"} {
			setScalar(s, sub, from, to)
		}
		setList(s, sub, "in", "enum")
	}
}

// enumIn is the short names of e's values whose numbers are (keep) or are not (!keep) listed.
func enumIn(e *protogen.Enum, nums protoreflect.List, keep bool) []any {
	listed := map[protoreflect.EnumNumber]bool{}
	for i := range nums.Len() {
		listed[protoreflect.EnumNumber(nums.Get(i).Int())] = true
	}
	out := []any{}
	for _, v := range e.Values {
		if v.Desc.Number() != 0 && listed[v.Desc.Number()] == keep {
			out = append(out, protoconv.ShortName(v.Desc))
		}
	}
	return out
}

func get(m protoreflect.Message, name protoreflect.Name) (protoreflect.Value, bool) {
	fd := m.Descriptor().Fields().ByName(name)
	if fd == nil || !m.Has(fd) {
		return protoreflect.Value{}, false
	}
	return m.Get(fd), true
}

func setInt(s object, m protoreflect.Message, from protoreflect.Name, to string) {
	if v, ok := get(m, from); ok {
		s[to] = v.Uint()
	}
}

func setScalar(s object, m protoreflect.Message, from protoreflect.Name, to string) {
	if v, ok := get(m, from); ok {
		s[to] = v.Interface()
	}
}

func setList(s object, m protoreflect.Message, from protoreflect.Name, to string) {
	v, ok := get(m, from)
	if !ok {
		return
	}
	l := v.List()
	out := make([]any, l.Len())
	for i := range l.Len() {
		out[i] = l.Get(i).Interface()
	}
	s[to] = out
}

func cloneObject(s object) object {
	out := make(object, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// comment is a leading comment as one text: lines joined with spaces, paragraphs (blank comment
// lines) with a blank line, buf:lint:ignore directives dropped.
func comment(c protogen.Comments) string {
	var paras, cur []string
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, strings.Join(cur, " "))
			cur = nil
		}
	}
	for line := range strings.SplitSeq(string(c), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "buf:lint:ignore"):
		case line == "":
			flush()
		default:
			cur = append(cur, line)
		}
	}
	flush()
	return strings.Join(paras, "\n\n")
}
