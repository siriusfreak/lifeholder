package protoconv

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// commonFiles are the files of lifeholder.common.v1.
func commonFiles() []protoreflect.FileDescriptor {
	return []protoreflect.FileDescriptor{
		commonv1.File_lifeholder_common_v1_date_proto, commonv1.File_lifeholder_common_v1_errors_proto,
		commonv1.File_lifeholder_common_v1_money_proto, commonv1.File_lifeholder_common_v1_page_proto,
		commonv1.File_lifeholder_common_v1_ref_proto, commonv1.File_lifeholder_common_v1_rules_proto,
		commonv1.File_lifeholder_common_v1_scope_proto, commonv1.File_lifeholder_common_v1_untrusted_proto,
	}
}

func TestShortAndParse(t *testing.T) {
	for e, want := range map[protoreflect.Enum]string{
		commonv1.ListScope_LIST_SCOPE_HOUSEHOLD:   "household",
		commonv1.RecordKind_RECORD_KIND_TAX_ITEM:  "tax_item",
		commonv1.Visibility_VISIBILITY_PRIVATE:    "private",
		commonv1.ListScope_LIST_SCOPE_UNSPECIFIED: "",
		commonv1.ListScope(99):                    "",
	} {
		if got := Short(e); got != want {
			t.Errorf("Short(%v) = %q, want %q", e, got, want)
		}
	}
	d := commonv1.ListScope(0).Descriptor()
	for _, s := range []string{"mine", "household", "all"} {
		n, ok := Parse(d, s)
		if !ok || Short(commonv1.ListScope(n)) != s {
			t.Errorf("Parse(%q) = %v, %v", s, n, ok)
		}
	}
	for _, s := range []string{"", "unspecified", "MINE", "Mine", "shared", "list_scope_mine"} {
		if n, ok := Parse(d, s); ok {
			t.Errorf("Parse(%q) = %v, want not found", s, n)
		}
	}
}

// Every value of every enum in lifeholder.common.v1 round-trips through its short name, so the
// prefix rule matches the names buf lint enforces.
func TestShortRoundTripsAllCommonEnums(t *testing.T) {
	enums := 0
	for _, f := range commonFiles() {
		for i := range f.Enums().Len() {
			ed := f.Enums().Get(i)
			enums++
			typ := dynamicpb.NewEnumType(ed)
			for j := range ed.Values().Len() {
				v := ed.Values().Get(j)
				if v.Number() == 0 {
					continue
				}
				s := Short(typ.New(v.Number()))
				if s == "" {
					t.Errorf("%s: no short name", v.FullName())
					continue
				}
				if n, ok := Parse(ed, s); !ok || n != v.Number() {
					t.Errorf("%s: Parse(%q) = %v, %v", v.FullName(), s, n, ok)
				}
			}
		}
	}
	if enums < 6 {
		t.Fatalf("only %d enums in lifeholder.common.v1", enums)
	}
}

func TestEnum(t *testing.T) {
	if v, ok := Enum[commonv1.ListScope]("household"); !ok || v != commonv1.ListScope_LIST_SCOPE_HOUSEHOLD {
		t.Fatalf("household = %v %v", v, ok)
	}
	for _, s := range []string{"", "unspecified", "HOUSEHOLD", "nope"} {
		if v, ok := Enum[commonv1.ListScope](s); ok || v != 0 {
			t.Errorf("%q = %v %v", s, v, ok)
		}
	}
}
