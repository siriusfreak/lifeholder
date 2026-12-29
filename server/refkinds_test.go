package server

import (
	"maps"
	"slices"
	"testing"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
)

// The record kinds of the composed app (ADR 0002 §4): every subject kind a module resolves into a
// citation or link is either a core kind, a lifeholder.common.v1 RecordKind value, or declared by
// that module's RecordKinds (a unit's kind, written as RECORD_KIND_EXTENSION with Ref.kind_name),
// so refs.ToProto never meets a kind the clients cannot read; every declared kind is resolved by
// its unit; and every RecordKind value but UNSPECIFIED and EXTENSION has a resolver, so the enum
// lists no kind the app cannot render.
func TestRecordKindsMatchResolvers(t *testing.T) {
	e := newE2E(t)
	kinds := e.app.refs.Kinds()
	if len(kinds) < 10 {
		t.Fatalf("only %d resolver kinds: %v", len(kinds), kinds)
	}

	resolvedBy := map[string]string{}
	for _, m := range e.app.modules.Modules() {
		for _, r := range m.Resolvers() {
			resolvedBy[r.SubjectKind()] = m.Name()
		}
	}
	if got := slices.Sorted(maps.Keys(resolvedBy)); !slices.Equal(got, kinds) {
		t.Errorf("the app's refs registry serves %v, the modules resolve %v", kinds, got)
	}

	provided, err := module.Capabilities[refs.RecordKindsProvider](e.app.modules)
	if err != nil {
		t.Fatal(err)
	}
	declared := make([]refs.Declared, 0, len(provided))
	for _, p := range provided {
		declared = append(declared, refs.Declared{Unit: p.Module, Kinds: p.Value.RecordKinds()})
	}
	set, err := refs.NewKindSet(declared...)
	if err != nil {
		t.Fatal(err)
	}
	if err := set.CheckResolved(resolvedBy); err != nil {
		t.Errorf("resolvers against declarations (proto/lifeholder/common/v1/ref.proto, RecordKinds): %v", err)
	}

	resolved := map[string]bool{}
	for _, k := range kinds {
		resolved[k] = true
		if _, ok := refs.KindToProto(k); !ok {
			if spec, declared := set.Lookup(k); !declared || spec.Unit == "" {
				t.Errorf("resolver kind %q has no RecordKind (proto/lifeholder/common/v1/ref.proto) and no unit declares it", k)
			}
		}
		if _, err := refs.KeyToProto(refs.Key{Kind: k}); err != nil {
			t.Errorf("resolver kind %q cannot be written as a Ref: %v", k, err)
		}
	}
	values := commonv1.RecordKind(0).Descriptor().Values()
	for i := range values.Len() {
		n := commonv1.RecordKind(values.Get(i).Number())
		if n == commonv1.RecordKind_RECORD_KIND_UNSPECIFIED || n == commonv1.RecordKind_RECORD_KIND_EXTENSION {
			continue
		}
		if k := refs.KindFromProto(n); !resolved[k] {
			t.Errorf("RecordKind %s (%q) has no resolver", values.Get(i).Name(), k)
		}
	}
}
