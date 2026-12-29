package scope

import (
	"testing"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

func TestListScopeProto(t *testing.T) {
	for v, want := range map[commonv1.ListScope]string{
		commonv1.ListScope_LIST_SCOPE_UNSPECIFIED: "", commonv1.ListScope_LIST_SCOPE_MINE: "mine",
		commonv1.ListScope_LIST_SCOPE_HOUSEHOLD: "household", commonv1.ListScope_LIST_SCOPE_ALL: "all",
	} {
		got, err := ListScopeFromProto(v)
		if err != nil || got != want {
			t.Errorf("ListScopeFromProto(%v) = %q, %v", v, got, err)
		}
		back, ok := ListScopeToProto(got)
		if !ok || back != v {
			t.Errorf("ListScopeToProto(%q) = %v, %v", got, back, ok)
		}
	}
	if _, err := ListScopeFromProto(42); err == nil {
		t.Error("ListScopeFromProto(42) accepted")
	}
	if _, ok := ListScopeToProto("shared"); ok {
		t.Error("ListScopeToProto(shared) accepted")
	}
}

func TestVisibilityProto(t *testing.T) {
	for _, v := range []Visibility{Private, Household} {
		back, err := VisibilityFromProto(VisibilityToProto(v))
		if err != nil || back != v {
			t.Errorf("round trip %s = %s, %v", v, back, err)
		}
	}
	if VisibilityToProto("public") != commonv1.Visibility_VISIBILITY_UNSPECIFIED {
		t.Error("VisibilityToProto(public) is set")
	}
	for _, v := range []commonv1.Visibility{commonv1.Visibility_VISIBILITY_UNSPECIFIED, 7} {
		if _, err := VisibilityFromProto(v); err == nil {
			t.Errorf("VisibilityFromProto(%v) accepted", v)
		}
	}
}
