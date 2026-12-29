package pipelines

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// kindFacts are facts of one subject kind without fields.
type kindFacts string

func (k kindFacts) SubjectKind() string { return string(k) }
func (kindFacts) Fields() Fields        { return Fields{} }
func (kindFacts) Facts(context.Context, scope.Scope, uuid.UUID) (map[string]any, error) {
	return map[string]any{}, nil
}

func TestCollectFacts(t *testing.T) {
	ps := []module.Provided[SubjectFactsProvider]{
		{Module: "finance", Value: Facts{kindFacts("account"), kindFacts("transaction")}},
		{Module: "shipments", Value: Facts{kindFacts("shipment")}},
	}
	got, err := CollectFacts(ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2].SubjectKind() != "shipment" {
		t.Fatalf("facts = %v", got)
	}
	ps = append(ps, module.Provided[SubjectFactsProvider]{Module: "cash", Value: Facts{kindFacts("account")}})
	if _, err := CollectFacts(ps); err == nil || !strings.Contains(err.Error(), "module cash") || !strings.Contains(err.Error(), "module finance") {
		t.Fatalf("second provider of a kind = %v", err)
	}
	if _, err := CollectFacts([]module.Provided[SubjectFactsProvider]{{Module: "x", Value: Facts{nil}}}); err == nil {
		t.Fatal("nil facts accepted")
	}
}

func TestUseFactsAddsToDeps(t *testing.T) {
	m := &Module{deps: Deps{Facts: []SubjectFacts{kindFacts("shipment")}}}
	m.UseFacts(kindFacts("account"))
	if len(m.deps.Facts) != 2 || m.deps.Facts[1].SubjectKind() != "account" {
		t.Fatalf("facts = %v", m.deps.Facts)
	}
}

func TestCollectRules(t *testing.T) {
	draft := func(string) Draft { return Draft{} }
	ps := []module.Provided[SystemRulesProvider]{
		{Module: "pipelines", Value: &Module{}},
		{Module: "nlpack", Value: rules{{Key: "nl.toeslag_due", Draft: draft}}},
	}
	got, err := CollectRules(ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(SystemRules)+1 || got[len(got)-1].Key != "nl.toeslag_due" {
		t.Fatalf("rules = %d", len(got))
	}
	dup := append(ps, module.Provided[SystemRulesProvider]{Module: "other", Value: rules{{Key: "nl.toeslag_due", Draft: draft}}})
	if _, err := CollectRules(dup); err == nil || !strings.Contains(err.Error(), "module other") || !strings.Contains(err.Error(), "module nlpack") {
		t.Fatalf("duplicate key = %v", err)
	}
	if _, err := CollectRules([]module.Provided[SystemRulesProvider]{{Module: "x", Value: rules{{Key: "x.y"}}}}); err == nil {
		t.Fatal("rule without a draft accepted")
	}
}

// rules supplies SystemRulesProvider.
type rules []SystemRule

func (r rules) SystemRules() []SystemRule { return r }

func TestUseSystemRulesChoosesTheSeeds(t *testing.T) {
	cat, err := events.NewCatalog(testSpecs...)
	if err != nil {
		t.Fatal(err)
	}
	reg := testRegistry(t)
	m, err := New(Deps{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	keys := func() []string {
		var out []string
		for _, r := range m.en.seeds.rules {
			out = append(out, r.Key)
		}
		return out
	}
	// Bind without collected rules seeds from this package's own list (the usable ones).
	if err := m.Bind(cat, reg); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(keys(), "finance.consent_expiring") {
		t.Fatalf("own seeds = %v", keys())
	}
	m.UseSystemRules(SystemRules[:1])
	if err := m.Bind(cat, reg); err != nil {
		t.Fatal(err)
	}
	if got := keys(); !slices.Equal(got, []string{"finance.consent_expiring"}) {
		t.Fatalf("seeds of the collected rules = %v", got)
	}
	m.UseSystemRules([]SystemRule{})
	if err := m.Bind(cat, reg); err != nil || len(keys()) != 0 {
		t.Fatalf("no collected rules: %v %v", keys(), err)
	}
}
