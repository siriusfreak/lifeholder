package protoconv

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"buf.build/go/protovalidate"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// violations validates m and returns "field:rule_id" of each violation, sorted; nil when valid.
func violations(t *testing.T, m proto.Message) []string {
	t.Helper()
	err := protovalidate.Validate(m)
	if err == nil {
		return nil
	}
	var verr *protovalidate.ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("validate %T: %v", m, err)
	}
	var out []string
	for _, v := range verr.Violations {
		out = append(out, protovalidate.FieldPathString(v.Proto.GetField())+":"+v.Proto.GetRuleId())
	}
	slices.Sort(out)
	return out
}

func check(t *testing.T, name string, m proto.Message, want ...string) {
	t.Helper()
	if got := violations(t, m); !slices.Equal(got, want) {
		t.Errorf("%s: violations %v, want %v", name, got, want)
	}
}

func TestMoneyRules(t *testing.T) {
	for _, a := range []string{"0", "12.34", "-0.5", "100", "123456789012345.1234", "-1.0001"} {
		check(t, "amount "+a, &commonv1.Money{Amount: a, Currency: "EUR"})
	}
	for _, a := range []string{"", "+1", "1e5", ".5", "1.", "1,00", "1.23456", "1234567890123456", " 1", "--1", "1 000"} {
		check(t, "amount "+a, &commonv1.Money{Amount: a, Currency: "EUR"}, "amount:string.pattern")
	}
	for _, c := range []string{"", "eur", "EURO", "E1R"} {
		check(t, "currency "+c, &commonv1.Money{Amount: "1", Currency: c}, "currency:string.pattern")
	}
	eur := &commonv1.Money{Amount: "1", Currency: "EUR"}
	check(t, "range", &commonv1.MoneyRange{Min: eur, Max: &commonv1.Money{Amount: "2", Currency: "EUR"}})
	check(t, "open range", &commonv1.MoneyRange{Min: eur})
	check(t, "range currencies", &commonv1.MoneyRange{Min: eur, Max: &commonv1.Money{Amount: "2", Currency: "USD"}},
		":lifeholder.money_range.currency")
	check(t, "range bound", &commonv1.MoneyRange{Min: &commonv1.Money{Amount: "x", Currency: "EUR"}}, "min.amount:string.pattern")
}

func TestDateRangeRules(t *testing.T) {
	check(t, "closed", &commonv1.DateRange{From: "2026-01-01", To: "2026-12-31"})
	check(t, "one day", &commonv1.DateRange{From: "2026-02-28", To: "2026-02-28"})
	check(t, "open", &commonv1.DateRange{})
	check(t, "open end", &commonv1.DateRange{From: "2026-01-01"})
	check(t, "order", &commonv1.DateRange{From: "2026-02-01", To: "2026-01-31"}, ":lifeholder.date_range.order")
	check(t, "format", &commonv1.DateRange{From: "2026-1-1", To: "2026-13-01"},
		"from:lifeholder.iso_date", "to:lifeholder.iso_date")
}

func TestRefRules(t *testing.T) {
	id := "3f1c0a4e-8b2d-4c6e-9f00-1a2b3c4d5e6f"
	check(t, "ok", &commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, Id: id})
	check(t, "no kind", &commonv1.Ref{Id: id}, "kind:enum.not_in")
	check(t, "unknown kind", &commonv1.Ref{Kind: 999, Id: id}, "kind:enum.defined_only")
	check(t, "no id", &commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK}, "id:string.uuid_empty")
	check(t, "bad id", &commonv1.Ref{Kind: commonv1.RecordKind_RECORD_KIND_TASK, Id: "task:1"}, "id:string.uuid")
}

func TestUntrustedTextRules(t *testing.T) {
	check(t, "no owner", &commonv1.UntrustedText{Text: "x", Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_SCAN})
	check(t, "owner", &commonv1.UntrustedText{Text: "x", Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL,
		OwnerRef: "3f1c0a4e-8b2d-4c6e-9f00-1a2b3c4d5e6f"})
	check(t, "bad owner", &commonv1.UntrustedText{OwnerRef: "me"}, "owner_ref:string.uuid")
}

// probe builds a message lifeholder.test.v1.Probe whose fields use the predefined rules of
// rules.proto, as a module's request would.
func probe(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	str := func(ext protoreflect.ExtensionType) *descriptorpb.FieldOptions {
		r := &validate.StringRules{}
		proto.SetExtension(r, ext, true)
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, validate.E_Field, &validate.FieldRules{Type: &validate.FieldRules_String_{String_: r}})
		return o
	}
	i32 := func(ext protoreflect.ExtensionType) *descriptorpb.FieldOptions {
		r := &validate.Int32Rules{}
		proto.SetExtension(r, ext, true)
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, validate.E_Field, &validate.FieldRules{Type: &validate.FieldRules_Int32{Int32: r}})
		return o
	}
	field := func(name string, n int32, typ descriptorpb.FieldDescriptorProto_Type, o *descriptorpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		return &descriptorpb.FieldDescriptorProto{Name: proto.String(name), JsonName: proto.String(name), Number: proto.Int32(n),
			Type: typ.Enum(), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), Options: o}
	}
	s, i := descriptorpb.FieldDescriptorProto_TYPE_STRING, descriptorpb.FieldDescriptorProto_TYPE_INT32
	fdp := &descriptorpb.FileDescriptorProto{
		Name:       proto.String("lifeholder/test/v1/probe.proto"),
		Package:    proto.String("lifeholder.test.v1"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"buf/validate/validate.proto", "lifeholder/common/v1/rules.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Probe"),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("day", 1, s, str(commonv1.E_IsoDate)),
				field("month", 2, s, str(commonv1.E_IsoMonth)),
				field("page_size", 3, i, i32(commonv1.E_PageSize)),
				field("page_token", 4, s, str(commonv1.E_PageToken)),
			},
		}},
	}
	fd, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return fd.Messages().ByName("Probe")
}

func TestPredefinedRules(t *testing.T) {
	md := probe(t)
	msg := func(set map[string]any) proto.Message {
		m := dynamicpb.NewMessage(md)
		for k, v := range set {
			m.Set(md.Fields().ByName(protoreflect.Name(k)), protoreflect.ValueOf(v))
		}
		return m
	}
	check(t, "empty", msg(nil))
	for _, d := range []string{"2026-01-31", "2024-02-29", "1999-12-01"} {
		check(t, "day "+d, msg(map[string]any{"day": d}))
	}
	// The shape only: 2026-02-30 passes here, clock.ParseDate rejects it.
	check(t, "day 2026-02-30", msg(map[string]any{"day": "2026-02-30"}))
	for _, d := range []string{"2026-1-31", "2026-00-10", "2026-13-01", "2026-01-32", "26-01-01", "2026-01-01T00:00:00Z", "2026/01/01"} {
		check(t, "day "+d, msg(map[string]any{"day": d}), "day:lifeholder.iso_date")
	}
	check(t, "month", msg(map[string]any{"month": "2026-11"}))
	for _, m := range []string{"2026-1", "2026-13", "2026-11-01", "202611"} {
		check(t, "month "+m, msg(map[string]any{"month": m}), "month:lifeholder.iso_month")
	}
	for _, n := range []int32{0, 1, 50, 200} {
		check(t, "page_size", msg(map[string]any{"page_size": n}))
	}
	for _, n := range []int32{-1, 201} {
		check(t, "page_size", msg(map[string]any{"page_size": n}), "page_size:lifeholder.page_size")
	}
	check(t, "page_token", msg(map[string]any{"page_token": "eyJpZCI6MX0="}))
	check(t, "page_token chars", msg(map[string]any{"page_token": "a b"}), "page_token:lifeholder.page_token")
	check(t, "page_token size", msg(map[string]any{"page_token": strings.Repeat("a", 513)}), "page_token:lifeholder.page_token")
}
