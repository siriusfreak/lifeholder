package retention

import (
	"os"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// The module's tests run with the German pack's retention rules, read from the pack's data folder
// (a core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/retention"), "packs/de/data/retention/")
	if err != nil {
		panic(err)
	}
	return s
}

// TestGermanRetentionRules: the German pack has every rule of the engine, in its order.
func TestGermanRetentionRules(t *testing.T) {
	var codes []string
	for _, r := range Rules {
		codes = append(codes, r.Code)
	}
	if !slices.Equal(codes, ruleCodes) {
		t.Errorf("rules %v, want %v", codes, ruleCodes)
	}
}

// TestNeutralRetention: without a pack no rule applies and the table is empty; the register lists
// the papers without a date.
func TestNeutralRetention(t *testing.T) {
	prev, prevRules := active.Load(), Rules
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { active.Store(prev); Rules = prevRules })
	if len(Rules) != 0 {
		t.Errorf("rules %v", Rules)
	}
	for _, d := range []Document{
		doc("other", "Reisepass", "", ""),
		doc("invoice", "Rechnung", "", "2023-05-01"),
		doc("receipt", "Kassenbon", "", "2023-05-01"),
		doc("tax_notice", "Einkommensteuerbescheid 2024", "", "2025-06-01"),
	} {
		if dec := Decide(d, Context{Viewer: me}); dec.Rule != "" || dec.KeepUntil != nil {
			t.Errorf("%s: %+v", d.Title, dec)
		}
		if _, _, ok := IsBescheid(d); ok {
			t.Errorf("%s is a Bescheid without a pack", d.Title)
		}
	}
}
