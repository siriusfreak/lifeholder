package tax

import (
	"testing"

	"github.com/google/uuid"
)

// An employer's expense statement in mail (§9.85) reaches the trip it settles as a reimbursement,
// replaces the bank credit of the same payout, and turns R101 from «unknown» into «credits_assumed»
// (only the total is known and it is not the trip's Verpflegungspauschalen).
func TestMailReimbursementMatchesTrip(t *testing.T) {
	trip := mkTrip(day(2025, 3, 3), day(2025, 3, 7), func(t *Trip) { t.Destination = "Hamburg" })
	other := mkTrip(day(2025, 4, 14), day(2025, 4, 15), func(t *Trip) { t.Destination = "Leipzig" })
	email := uuid.New()
	c, ok := CandidateFromMailReimbursement(MailReimbursement{EmailID: email, From: day(2025, 3, 3), To: day(2025, 3, 7),
		Place: "Hamburg", Amount: dec("245.80"), Currency: "EUR"})
	if !ok || c.Kind != CostReimbursement || c.SourceKind != CostSourceEmail || c.SourceID != email || !c.On.Equal(day(2025, 3, 7)) {
		t.Fatalf("candidate = %+v %v", c, ok)
	}
	if _, ok := CandidateFromMailReimbursement(MailReimbursement{EmailID: email, To: day(2025, 3, 7), Amount: dec("10"), Currency: "USD"}); ok {
		t.Error("a foreign-currency statement became a candidate")
	}
	if _, ok := CandidateFromMailReimbursement(MailReimbursement{EmailID: email, To: day(2025, 3, 7), Amount: dec("0")}); ok {
		t.Error("nothing reimbursed became a candidate")
	}
	payout := CostCandidate{SourceKind: CostSourceTransaction, SourceID: uuid.New(), On: day(2025, 4, 25), Amount: dec("245.80"),
		Kind: CostReimbursement, Text: "reisekosten"}
	otherCredit := CostCandidate{SourceKind: CostSourceTransaction, SourceID: uuid.New(), On: day(2025, 4, 25), Amount: dec("90"),
		Kind: CostReimbursement, Text: "reisekosten"}
	got := MatchCosts([]Trip{trip, other}, []CostCandidate{c, payout, otherCredit})
	if len(got[0]) != 1 || got[0][0].SourceKind != CostSourceEmail {
		t.Fatalf("trip costs = %+v", got[0])
	}
	if len(got[1]) != 1 || got[1][0].SourceID != otherCredit.SourceID {
		t.Errorf("the April trip keeps its own credit: %+v", got[1])
	}
	// The statement belongs to its own trip only, never one a month later.
	if d := tripDistance(other, c); d >= 0 {
		t.Errorf("statement fits another trip: %d", d)
	}

	trip.Status = TripSuggested
	trip.Costs = []TripCost{cost(CostTransport, "180", func(k *TripCost) { k.On = day(2025, 3, 3) }), cost(CostReimbursement, "245.80", func(k *TripCost) {
		k.On = day(2025, 3, 7)
		k.SourceKind, k.SourceID = CostSourceEmail, &email
	})}
	ds := Evaluate(NewRuleContext(tripsSnapshot(2025, TripFacts{Trips: []Trip{trip}, Claims: []WorkClaim{{Kind: ClaimTrips,
		Status: ClaimSuggested}}})))
	r101, ok := findDraft(ds, "R101")
	if !ok || r101.Variant != "credits_assumed" || r101.Params["assumed"] != "1" || !r101.Private || !hasEvidence(r101.Cites, CostSourceEmail) {
		t.Errorf("R101 = %+v", r101)
	}
}

// A reimbursement read from an expense statement in mail and the same reimbursement entered by hand
// (plan_trip reimbursed_*, reimbursement_known) count once: the entered figures replace the trip's
// credits, they never add to them.
func TestMailAndManualReimbursementCountOnce(t *testing.T) {
	p, x := tp(t, 2025)
	email := uuid.New()
	base := func(mod ...func(*Trip)) Trip {
		return mkTrip(day(2025, 3, 3), day(2025, 3, 7), append([]func(*Trip){func(t *Trip) {
			t.Destination = "Hamburg"
			t.Costs = []TripCost{cost(CostTransport, "180"), cost(CostReimbursement, "245.80", func(k *TripCost) {
				k.On = day(2025, 3, 7)
				k.SourceKind, k.SourceID = CostSourceEmail, &email
			})}
		}}, mod...)...)
	}
	fromMail := ComputeTrip(p, x, base(), nil)
	manual := ComputeTrip(p, x, base(func(t *Trip) {
		t.ReimbursementKnown = true
		t.ReimbursedTravel, t.ReimbursedMeals = dec("180"), dec("65.80")
	}), nil)
	for name, c := range map[string]TripCalc{"mail": fromMail, "mail+manual": manual} {
		if got := c.ReimbTravel.Add(c.ReimbMeals); !got.Equal(dec("245.80")) {
			t.Errorf("%s: reimbursement counted %s, want 245.80 once", name, got)
		}
	}
	if !fromMail.Net.Equal(manual.Net) {
		t.Errorf("net mail %s, mail+manual %s", fromMail.Net, manual.Net)
	}
}

// list_trips hides an expense statement's email from a token without mail access (§9.11).
func TestTripCostsOutHidesEmailSource(t *testing.T) {
	email := uuid.New()
	c := cost(CostReimbursement, "245.80", func(k *TripCost) {
		k.On, k.Label = day(2025, 3, 7), "Reisekostenabrechnung"
		k.SourceKind, k.SourceID = CostSourceEmail, &email
	})
	if o := tripCostsOut([]TripCost{c}, true)[0]; o.Ref != "email:"+email.String() || o.MailHidden {
		t.Errorf("with mail = %+v", o)
	}
	if o := tripCostsOut([]TripCost{c}, false)[0]; o.Ref != "" || o.Label != "" || !o.MailHidden || o.AmountEUR != "245.80" {
		t.Errorf("without mail = %+v", o)
	}
}
