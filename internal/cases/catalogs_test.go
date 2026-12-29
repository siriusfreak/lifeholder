package cases

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// The module's tests run with the German pack's case steps, read from the pack's data folder (a
// core package never imports a pack; ADR 0004 §6), bound as the composition root binds them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/cases"), "packs/de/data/cases/")
	if err != nil {
		panic(err)
	}
	return s
}

// TestGermanCaseSteps: the steps of each case kind as the pack orders them, each step with a law
// a link resolves.
func TestGermanCaseSteps(t *testing.T) {
	want := map[Kind][]string{
		KindAccident: {"liability_notice", "evidence", "limitation"}, KindInsuranceClaim: {"claim_notice", "limitation"},
		KindDispute: {"limitation"}, KindTax: {"einspruch"}, KindResidence: {"extend_before_expiry", "proofs"},
		KindNaturalisation: {"requirements", "proofs"}, KindPension: {"check_history", "object_history"}, KindMove: {"anmeldung"},
	}
	opened := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	for k, keys := range want {
		var got []string
		for _, st := range steps(region.Neutral().Rules, k, opened, nil, "en") {
			got = append(got, st.Key)
			if st.Law != "" && st.URL == "" {
				t.Errorf("%s/%s: no link", k, st.Key)
			}
		}
		if !slices.Equal(got, keys) {
			t.Errorf("%s: %v, want %v", k, got, keys)
		}
	}
	if st := steps(region.Neutral().Rules, KindAccident, opened, nil, "en"); st[2].Due.Format(time.DateOnly) != "2029-12-31" {
		t.Errorf("limitation %v", st[2].Due)
	}
}

// TestNeutralCaseSteps: without a pack a case suggests no steps and knows no notice.
func TestNeutralCaseSteps(t *testing.T) {
	prev := activeSteps.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { activeSteps.Store(prev) })
	opened := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	for _, k := range Kinds {
		if st := steps(region.Neutral().Rules, k, opened, &opened, "en"); len(st) != 0 {
			t.Errorf("%s: %v", k, st)
		}
	}
	if latestBescheid([]Item{{Kind: ItemDocument, Title: "Steuerbescheid", OccurredOn: &opened}}) != nil {
		t.Error("a notice without a pack")
	}
}
