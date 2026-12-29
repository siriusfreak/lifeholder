package protoconv

import (
	"strings"
	"unicode"

	"google.golang.org/protobuf/reflect/protoreflect"
)

// Short is the short name of an enum value: its name without the enum's prefix, in lower case
// (LIST_SCOPE_MINE -> "mine", RECORD_KIND_TAX_ITEM -> "tax_item"). These are the values the REST
// API and the MCP tools use. The zero value (…_UNSPECIFIED) and unknown numbers give "".
func Short(e protoreflect.Enum) string {
	if e.Number() == 0 {
		return ""
	}
	v := e.Descriptor().Values().ByNumber(e.Number())
	if v == nil {
		return ""
	}
	return ShortName(v)
}

// ShortName is Short of a value descriptor (the zero value included: "unspecified").
func ShortName(v protoreflect.EnumValueDescriptor) string {
	return strings.ToLower(strings.TrimPrefix(string(v.Name()), prefix(v.Parent().(protoreflect.EnumDescriptor))))
}

// Parse finds the value of enum d whose short name is s. "" and the zero value are not found.
func Parse(d protoreflect.EnumDescriptor, s string) (protoreflect.EnumNumber, bool) {
	if s == "" || strings.ToLower(s) != s {
		return 0, false
	}
	v := d.Values().ByName(protoreflect.Name(prefix(d) + strings.ToUpper(s)))
	if v == nil || v.Number() == 0 {
		return 0, false
	}
	return v.Number(), true
}

// prefix is the value prefix buf lint (ENUM_VALUE_PREFIX) requires: the enum name in upper snake
// case and "_" (ListScope -> "LIST_SCOPE_").
func prefix(d protoreflect.EnumDescriptor) string {
	var b strings.Builder
	for i, r := range string(d.Name()) {
		if i > 0 && unicode.IsUpper(r) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(r))
	}
	return b.String() + "_"
}

// Enum is the value of enum E whose short name is s (Parse for a generated enum type); ok is false
// for "" and unknown names, which give the zero value.
func Enum[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) (E, bool) {
	var zero E
	n, ok := Parse(zero.Descriptor(), s)
	return E(n), ok
}

// Of is Enum for an answer: "" and unknown names give the zero value.
func Of[E interface {
	~int32
	Descriptor() protoreflect.EnumDescriptor
}](s string) E {
	e, _ := Enum[E](s)
	return e
}
