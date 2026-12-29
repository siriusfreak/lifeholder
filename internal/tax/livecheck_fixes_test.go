package tax

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The material line of a craftsman's invoice (labour known to be 0) earns no §35a credit, so it is
// neither suggested (R040) nor taken by a bulk accept; the labour line is.
func TestMaterial35aLineNotSuggestable(t *testing.T) {
	p := regPurchase(ownerID, scope.Household, "Malermeister Schulz", time.Date(2025, 10, 20, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Arbeitskosten Malerarbeiten", amount: "600", cat: LineHandwerker},
		lineSpec{desc: "Material (Farbe, Abdeckung)", amount: "400", cat: LineHandwerker})
	p.Lines[0].LabourEUR = ptr(dec("600"))
	p.Lines[1].LabourEUR = ptr(dec("0"))
	params, _ := ParamsFor(2025)
	if c := calcLine(p, p.Lines[0], false, params); !c.Suggestable(false) {
		t.Fatalf("labour line: flags %v not suggestable", c.Flags)
	}
	if c := calcLine(p, p.Lines[1], false, params); c.Suggestable(true) {
		t.Fatal("material line with zero labour must not be suggestable")
	}
	// Labour not yet known: still suggested (R041 asks for the split).
	p.Lines[1].LabourEUR = nil
	if c := calcLine(p, p.Lines[1], false, params); !c.Suggestable(false) {
		t.Fatal("a line with unknown labour stays suggestable")
	}
}

// Finance files phone and internet under housing.internet; such a bare booking is a purchase of the
// class telekommunikation_20 (R 9.1 Abs. 5 LStR).
func TestBankCandidateTelecomFinanceKey(t *testing.T) {
	for key, want := range map[string]bool{"housing.internet": true, "subscriptions.telecom": true,
		"shopping.electronics": true, "": true, "food.groceries": false} {
		if got := bankCandidate(Outflow{CategoryKey: key}, "some-shop"); got != want {
			t.Errorf("%q: got %v, want %v", key, got, want)
		}
	}
	if !bankCandidate(Outflow{CategoryKey: "leisure"}, "telekom-deutschland-gmbh") {
		t.Error("a provider of the merchant table is a candidate")
	}
}

// A policy found through mail or a document is named after its insurer, never with a raw type key.
func TestInsuranceNameWithoutTypeKey(t *testing.T) {
	if got := insuranceName("Muster Versicherung AG", InsHaftpflicht); got != "Muster Versicherung AG" {
		t.Fatalf("got %q", got)
	}
}
