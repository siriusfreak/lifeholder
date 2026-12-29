package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestPurchaseToolsDuplicates (§9.83): copies of one payment in the register — a hosting invoice
// PDF, its invoice mail and its receipt mail. list_tax_purchases links the copies to the line kept;
// accept_all_undecided skips the copies, and the kept line too once a copy is accepted; accepting
// two copies raises R019 «accepted_duplicate»; plan_tax_purchases{duplicate_of} rejects a copy
// (apply, revert). The spouse's private copy of her own payment is never part of A's groups, and
// duplicate_of cannot name it.
func TestPurchaseToolsDuplicates(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	member := func(kind, role string) []PurchaseMember {
		return []PurchaseMember{{SubjectKind: kind, SubjectID: uuid.New(), Role: role}}
	}
	cloud := []lineSpec{{desc: "Cloud Server", amount: "11.90", cat: LineArbeitsmittel, sub: "software_cloud"}}
	kept := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hoster Online GmbH", paid: day(2025, 3, 18),
		members: member(memberDocument, roleDocument), lines: cloud}).Lines[0].ID
	inv := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hoster", paid: day(2025, 3, 19),
		flags: []string{FlagPossibleDuplicate}, members: member(memberExtraction, roleInvoice), lines: cloud}).Lines[0].ID
	rec := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hoster", paid: day(2025, 3, 25),
		flags: []string{FlagPossibleDuplicate}, members: member(memberExtraction, roleReceipt), lines: cloud}).Lines[0].ID
	spouse := seedPurchase(t, f.db, b, purchaseSpec{vis: scope.Private, merchant: "Hoster Online GmbH", paid: day(2025, 3, 18),
		members: member(memberDocument, roleDocument), lines: cloud}).Lines[0].ID

	list := func() map[string]PurchaseLineOut {
		t.Helper()
		out, err := listPurchasesForAgent(ctx, f.svc, a, ListPurchasesInput{Year: 2025})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]PurchaseLineOut{}
		for _, l := range out.Lines {
			m[l.ID] = l
		}
		return m
	}
	ls := list()
	if len(ls) != 3 {
		t.Fatalf("A sees %d lines", len(ls))
	}
	if k := ls[kept.String()]; len(k.Duplicates) != 2 || k.DuplicateOf != "" || !k.BulkAcceptable {
		t.Errorf("kept line %+v", k)
	}
	for _, id := range []uuid.UUID{inv, rec} {
		if c := ls[id.String()]; c.DuplicateOf != kept.String() || c.BulkAcceptable {
			t.Errorf("copy %s: %+v", id, c)
		}
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(NewPurchaseDecideAction(f.svc))
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	plan := func(in PlanPurchasesInput) (actions.Planned, map[uuid.UUID]PurchaseDecideChange) {
		t.Helper()
		params, summary, err := planPurchases(ctx, f.svc, a, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(params)
		if err := reg.ValidateParams(ActionPurchaseDecide, raw); err != nil {
			t.Fatal(err)
		}
		pl, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPurchaseDecide, Params: raw, Summary: summary,
			Origin: actions.OriginMCP, OriginRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		var r PurchaseDecideResult
		if err := json.Unmarshal(pl.Preview, &r); err != nil {
			t.Fatal(err)
		}
		out := map[uuid.UUID]PurchaseDecideChange{}
		for _, c := range r.Changes {
			out[c.ID] = c
		}
		return pl, out
	}
	apply := func(pl actions.Planned) {
		t.Helper()
		if res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
			t.Fatalf("apply = %+v, %v", res, err)
		}
	}
	decision := func(id uuid.UUID) LineDecision {
		t.Helper()
		v, err := f.svc.PurchaseLine(ctx, a, id)
		if err != nil {
			t.Fatal(err)
		}
		return v.Line.Decision
	}
	findings := func() []Draft {
		t.Helper()
		snap, err := f.svc.Snapshot(ctx, a, 2025)
		if err != nil {
			t.Fatal(err)
		}
		return acceptedDuplicates(NewRuleContext(snap))
	}

	// Bulk accept: the kept line, never a copy.
	_, pv := plan(PlanPurchasesInput{Year: 2025, AcceptAllUndecided: true})
	if pv[kept].Outcome != "changed" || pv[inv].Reason != skipPossibleDuplicate || pv[rec].Reason != skipPossibleDuplicate {
		t.Fatalf("bulk preview %+v", pv)
	}
	// The person accepts a copy on purpose: then the kept line is no bulk accept either.
	pl, _ := plan(PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: inv.String(), Decision: "accept"}}})
	apply(pl)
	if decision(inv) != DecisionAccepted {
		t.Fatal("explicit accept of a possible copy refused")
	}
	if _, pv = plan(PlanPurchasesInput{Year: 2025, AcceptAllUndecided: true}); pv[kept].Reason != skipPossibleDuplicate {
		t.Errorf("kept line of an accepted copy: %+v", pv[kept])
	}
	if ls = list(); ls[kept.String()].BulkAcceptable {
		t.Error("kept line still bulk-acceptable")
	}
	if fs := findings(); len(fs) != 0 {
		t.Errorf("one accepted copy is no double count: %+v", fs)
	}
	// Both accepted: R019 names the payment counted twice.
	pl, _ = plan(PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: kept.String(), Decision: "accept"}}})
	apply(pl)
	fs := findings()
	if len(fs) != 1 || fs[0].Params["count"] != "2" || !fs[0].Private {
		t.Fatalf("accepted duplicates %+v", fs)
	}
	// duplicate_of rejects the copy; revert accepts it again.
	pl, pv = plan(PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: inv.String(), DuplicateOf: kept.String()}}})
	if c := pv[inv]; c.Outcome != "changed" || c.DuplicateOf != kept.String() || c.To == nil || c.To.Decision != string(DecisionRejected) {
		t.Fatalf("duplicate_of preview %+v", c)
	}
	apply(pl)
	if decision(inv) != DecisionRejected || decision(kept) != DecisionAccepted || len(findings()) != 0 {
		t.Fatalf("after duplicate_of: %s %s %d findings", decision(inv), decision(kept), len(findings()))
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if decision(inv) != DecisionAccepted {
		t.Error("revert did not restore the accept")
	}

	// Bad input: itself, another decision, the spouse's private line.
	for _, in := range []PlanPurchasesInput{
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: inv.String(), DuplicateOf: inv.String()}}},
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: inv.String(), DuplicateOf: kept.String(), Decision: "accept"}}},
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: inv.String(), DuplicateOf: "nope"}}},
	} {
		if _, _, err := planPurchases(ctx, f.svc, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in.Lines, err)
		}
	}
	if _, _, err := planPurchases(ctx, f.svc, a, PlanPurchasesInput{Year: 2025,
		Lines: []PlanPurchaseLine{{ID: rec.String(), DuplicateOf: spouse.String()}}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("duplicate_of the spouse's private line: %v", err)
	}
	// Params naming it anyway: the action skips the line and leaves it undecided.
	raw, _ := json.Marshal(PurchaseDecideParams{Year: 2025, Lines: []PurchaseDecision{{ID: rec, DuplicateOf: &spouse}}})
	p3, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPurchaseDecide, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	var r PurchaseDecideResult
	if err := json.Unmarshal(p3.Preview, &r); err != nil || r.Skipped != 1 || r.Changes[0].Reason != skipDuplicateOf {
		t.Fatalf("preview %s", p3.Preview)
	}
	if decision(rec) != DecisionPending {
		t.Error("the copy was decided")
	}
}

// TestRecheckForeignItems (§9.83): a receipt stored before the fix — its USD item taken as euros
// and a negative difference line — queues its year once a USD fixing exists; the refresh gives the
// item the EUR total and drops the difference line; the next recheck has nothing to do.
func TestRecheckForeignItems(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	f.src.mail = []MailPurchase{{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt",
		Merchant: "Code Host", Currency: "EUR", Total: ptr(dec("48.10")), Date: dp(day(2025, 3, 26)),
		Items: []PurchaseItem{item("Team plan", "50.00")}}}
	f.refresh(t, A, 2025) // no fx wired: the old shape, 50.00 and a −1.90 difference line
	p := f.purchases(t, A, 2025)[0]
	if len(p.Lines) != 2 || p.Lines[1].LineNo != differenceLineNo {
		t.Fatalf("old shape: %+v", p.Lines)
	}
	ctx := context.Background()
	f.svc.sources.FX = &fakeFX{quotes: map[string][]fxport.Quote{"USD": {{Day: day(2025, 3, 26), PerEUR: dec("1.0788")}}}}
	before := f.jobsOf("tax.purchases_refresh")
	years, err := f.svc.RecheckPurchaseFX(ctx, A)
	if err != nil || !slices.Equal(years, []int{2025}) || f.jobsOf("tax.purchases_refresh") != before+1 {
		t.Fatalf("recheck: %v %v", years, err)
	}
	f.refresh(t, A, 2025)
	p = f.purchases(t, A, 2025)[0]
	if len(p.Lines) != 1 || !p.Lines[0].AmountEUR.Equal(dec("48.10")) {
		t.Fatalf("repaired: %+v", p.Lines)
	}
	if years, err := f.svc.RecheckPurchaseFX(ctx, A); err != nil || len(years) != 0 {
		t.Errorf("second recheck: %v %v", years, err)
	}
}
