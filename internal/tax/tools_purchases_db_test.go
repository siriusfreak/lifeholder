package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// list_tax_purchases and plan_tax_purchases: the list shows the caller's own and shared lines with
// totals and merchant counts, never the spouse's private ones; «accept every undecided line except
// these» plans (dry run, nothing changes), applies and reverts; a merchant reject and a single line
// decision with a work share; the spouse's private line stays invisible and untouched throughout.
func TestPurchaseToolsPlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	pay := func() []PurchaseMember {
		return []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}}
	}
	var cloud []uuid.UUID
	for m := time.March; m <= time.May; m++ {
		p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hetzner", paid: day(2025, m, 14), members: pay(),
			lines: []lineSpec{{desc: "Cloud Server", amount: "7.00", cat: LineArbeitsmittel, sub: "software_cloud"}}})
		cloud = append(cloud, p.Lines[0].ID)
	}
	book := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Buchladen", paid: day(2025, 6, 10), members: pay(),
		lines: []lineSpec{{desc: "Fachbuch Go", amount: "39.90", cat: LineFortbildung, sub: "books"}}}).Lines[0].ID
	unsure := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Elektro", paid: day(2025, 7, 1), members: pay(),
		lines: []lineSpec{{desc: "Kabel", amount: "12", cat: LineArbeitsmittel, sub: "peripherals", conf: "0.3"}}}).Lines[0].ID
	snacks := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Kiosk", paid: day(2025, 8, 1), members: pay(),
		lines: []lineSpec{{desc: "Snacks", amount: "6", cat: LineWKOther}}}).Lines[0].ID
	spouse := seedPurchase(t, f.db, b, purchaseSpec{vis: scope.Private, merchant: "Hetzner", paid: day(2025, 4, 9), members: pay(),
		lines: []lineSpec{{desc: "Cloud Server", amount: "9.99", cat: LineArbeitsmittel, sub: "software_cloud"}}}).Lines[0].ID

	line := func(s scope.Scope, id uuid.UUID) PurchaseLineView {
		t.Helper()
		v, err := f.svc.PurchaseLine(ctx, s, id)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	ids := func(ls []PurchaseLineOut) []string {
		var out []string
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return out
	}

	// The list: A's six lines, not B's private one; merchant counts and totals.
	list, err := listPurchasesForAgent(ctx, f.svc, a, ListPurchasesInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if list.LinesTotal != 6 || slices.Contains(ids(list.Lines), spouse.String()) {
		t.Fatalf("A's list = %v", ids(list.Lines))
	}
	if list.Totals.Undecided != 6 || list.Totals.GrossEUR != "78.90" || len(list.Merchants) != 4 ||
		list.Merchants[0].MerchantNorm != "hetzner" || list.Merchants[0].Undecided != 3 || list.Merchants[0].Fix == nil {
		t.Fatalf("totals %+v merchants %+v", list.Totals, list.Merchants)
	}
	for _, l := range list.Lines {
		if l.ID == unsure.String() && l.BulkAcceptable {
			t.Error("an uncertain line is bulk-acceptable")
		}
		if l.ID == book.String() && (l.TaxYear != 2025 || l.Deductible != "39.90" || l.Visibility != "household" || !l.Mine) {
			t.Errorf("book line %+v", l)
		}
	}
	listB, err := listPurchasesForAgent(ctx, f.svc, b, ListPurchasesInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(listB.Lines); len(got) != 2 || !slices.Contains(got, spouse.String()) || !slices.Contains(got, book.String()) {
		t.Fatalf("B's list = %v (her own and the shared book only)", got)
	}
	if _, err := listPurchasesForAgent(ctx, f.svc, a, ListPurchasesInput{Year: 2025, Status: "maybe"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad status: %v", err)
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	act := NewPurchaseDecideAction(f.svc)
	reg, err := actions.NewRegistry(act)
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionPurchaseDecide) {
		t.Fatal("tax.purchase_decide is not MCP-applicable")
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	plan := func(s scope.Scope, in PlanPurchasesInput) (actions.Planned, PurchaseDecideResult) {
		t.Helper()
		params, summary, err := planPurchases(ctx, f.svc, s, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(params)
		if err := reg.ValidateParams(ActionPurchaseDecide, raw); err != nil {
			t.Fatal(err)
		}
		pl, err := props.Plan(ctx, s, actions.NewProposal{Kind: ActionPurchaseDecide, Params: raw, Summary: summary,
			Origin: actions.OriginMCP, OriginRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		var preview PurchaseDecideResult
		if err := json.Unmarshal(pl.Preview, &preview); err != nil {
			t.Fatal(err)
		}
		return pl, preview
	}
	outcomes := func(r PurchaseDecideResult) map[uuid.UUID]string {
		out := map[uuid.UUID]string{}
		for _, c := range r.Changes {
			out[c.ID] = c.Outcome + "/" + c.Reason
		}
		return out
	}

	// Accept every undecided line except the snacks: the preview lists each line, nothing changes yet.
	pl, preview := plan(a, PlanPurchasesInput{Year: 2025, AcceptAllUndecided: true, Except: []string{snacks.String()}})
	got := outcomes(preview)
	want := map[uuid.UUID]string{cloud[0]: "changed/", cloud[1]: "changed/", cloud[2]: "changed/", book: "changed/",
		unsure: "skipped/" + skipNeedsReview}
	if len(got) != len(want) {
		t.Fatalf("preview %v", got)
	}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("preview %s = %q, want %q", id, got[id], w)
		}
	}
	if line(a, cloud[0]).Line.Decision != DecisionPending {
		t.Fatal("the plan changed a line")
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	for _, id := range append(slices.Clone(cloud), book) {
		if v := line(a, id); v.Line.Decision != DecisionAccepted || v.Item == nil || v.Item.Status != ItemConfirmed {
			t.Errorf("line %s after apply: %s item %+v", id, v.Line.Decision, v.Item)
		}
	}
	for _, id := range []uuid.UUID{snacks, unsure} {
		if v := line(a, id); v.Line.Decision != DecisionPending {
			t.Errorf("left-out line %s = %s", id, v.Line.Decision)
		}
	}
	if v := line(b, spouse); v.Line.Decision != DecisionPending || v.Item != nil {
		t.Fatalf("the spouse's private line was touched: %s %+v", v.Line.Decision, v.Item)
	}
	acc, _ := listPurchasesForAgent(ctx, f.svc, a, ListPurchasesInput{Year: 2025, Status: "accepted"})
	if acc.LinesTotal != 4 || acc.Totals.AcceptedDeductible != "60.90" {
		t.Fatalf("accepted %d, totals %+v", acc.LinesTotal, acc.Totals)
	}

	// Revert: every line back to undecided, its item no longer confirmed.
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range append(slices.Clone(cloud), book) {
		if v := line(a, id); v.Line.Decision != DecisionPending || (v.Item != nil && v.Item.Status == ItemConfirmed) {
			t.Errorf("line %s after revert: %s item %+v", id, v.Line.Decision, v.Item)
		}
	}

	// A merchant reject and a single line with a work share in one plan.
	pl2, preview2 := plan(a, PlanPurchasesInput{Year: 2025, Merchant: "hetzner", MerchantAction: "reject",
		Lines: []PlanPurchaseLine{{ID: book.String(), Decision: "accept", WorkShare: ptr("0.5")}}})
	if preview2.Changed != 4 || preview2.Skipped != 0 {
		t.Fatalf("preview2 %+v", preview2)
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl2.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply2 = %+v, %v", res, err)
	}
	if v := line(a, book); v.Line.Decision != DecisionAccepted || v.Calc.Deductible.StringFixed(2) != "19.95" {
		t.Errorf("book %s %s", v.Line.Decision, v.Calc.Deductible)
	}
	for _, id := range cloud {
		if v := line(a, id); v.Line.Decision != DecisionRejected {
			t.Errorf("cloud %s = %s", id, v.Line.Decision)
		}
	}
	if v := line(b, spouse); v.Line.Decision != DecisionPending {
		t.Fatal("a merchant reject reached the spouse's private line")
	}
	if _, err := props.RevertNow(ctx, a, pl2.ID); err != nil {
		t.Fatal(err)
	}
	if v := line(a, book); v.Line.Decision != DecisionPending || v.Line.WorkShare != nil {
		t.Errorf("book after revert %s share %v", v.Line.Decision, v.Line.WorkShare)
	}

	// The spouse's private line by id: the plan refuses it, and params naming it find nothing.
	if _, _, err := planPurchases(ctx, f.svc, a, PlanPurchasesInput{Year: 2025,
		Lines: []PlanPurchaseLine{{ID: spouse.String(), Decision: "accept"}}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("plan with the spouse's private line: %v", err)
	}
	raw, _ := json.Marshal(PurchaseDecideParams{Year: 2025, Lines: []PurchaseDecision{{ID: spouse, Decision: ptr("reject")}}})
	pl3, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPurchaseDecide, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl3.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply3 = %+v, %v", res, err)
	} else {
		var r PurchaseDecideResult
		if err := json.Unmarshal(res[0].Result, &r); err != nil || r.NotFound != 1 || r.Changes[0].From != nil {
			t.Fatalf("result3 %s", res[0].Result)
		}
	}
	if v := line(b, spouse); v.Line.Decision != DecisionPending {
		t.Fatal("the spouse's private line was decided")
	}

	// §9.82: the shared line moves to the spouse who uses it for work (person by role), and back.
	pl4, preview4 := plan(a, PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), Person: ptr("spouse")}}})
	if preview4.Changed != 1 || preview4.Changes[0].To == nil || preview4.Changes[0].To.Person == nil ||
		*preview4.Changes[0].To.Person != b.UserID.String() {
		t.Fatalf("preview4 %+v", preview4)
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl4.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply4 = %+v, %v", res, err)
	}
	if v := line(a, book); v.Line.PersonUserID == nil || *v.Line.PersonUserID != b.UserID {
		t.Fatalf("book person %v", v.Line.PersonUserID)
	}
	if _, err := props.RevertNow(ctx, a, pl4.ID); err != nil {
		t.Fatal(err)
	}
	if v := line(a, book); v.Line.PersonUserID != nil {
		t.Errorf("book person after revert %v", v.Line.PersonUserID)
	}

	// Bad input.
	for _, in := range []PlanPurchasesInput{
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), Person: ptr("nobody")}}},
		{Year: 2025},
		{Year: 2025, Merchant: "hetzner"},
		{Year: 2025, Merchant: "Hetzner!", MerchantAction: "accept"},
		{Year: 2025, AcceptAllUndecided: true, Merchant: "hetzner", MerchantAction: "accept"},
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), Decision: "maybe"}}},
		{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), WorkShare: ptr("1.5")}}},
	} {
		if _, _, err := planPurchases(ctx, f.svc, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
}

// tax_sheet returns the page's sheet: the caller's Anlage N with Kennzahlen and sources, the
// household forms, and never the spouse's private wage.
func TestTaxSheetTool(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household), employee(b.UserID, "31234", scope.Private)}
	sheet := func(s scope.Scope) TaxSheetOutput {
		t.Helper()
		sh, _, err := f.svc.Sheet(ctx, s, 2025)
		if err != nil {
			t.Fatal(err)
		}
		return sheetForAgent(sh, s)
	}
	find := func(out TaxSheetOutput, form, person, field string) *TaxSheetLineOut {
		for _, fo := range out.Forms {
			if fo.Form != form || fo.Person != person {
				continue
			}
			for i := range fo.Lines {
				if fo.Lines[i].Field == field {
					return &fo.Lines[i]
				}
			}
		}
		return nil
	}
	outA := sheet(a)
	if outA.Year != 2025 || len(outA.Forms) == 0 {
		t.Fatalf("sheet %+v", outA)
	}
	brutto := find(outA, string(FormN), "me", "brutto")
	if brutto == nil || brutto.Value != "60000.00" || brutto.Kennzahl != "110" || brutto.Unit != "EUR" || len(brutto.Sources) == 0 {
		t.Fatalf("A's Anlage N brutto = %+v", brutto)
	}
	if find(outA, string(FormMain), "household", "veranlagungsart") == nil {
		t.Error("no household main form line")
	}
	for _, fo := range outA.Forms {
		if fo.Person == "spouse" && fo.Form == string(FormN) {
			for _, l := range fo.Lines {
				if l.Value == "31234.00" {
					t.Fatal("A's sheet shows the spouse's private wage")
				}
			}
		}
	}
	if raw, _ := json.Marshal(outA); strings.Contains(string(raw), "31234.00") {
		t.Fatal("A's sheet carries the spouse's private wage")
	}
	outB := sheet(b)
	if l := find(outB, string(FormN), "me", "brutto"); l == nil || l.Value != "31234.00" {
		t.Fatalf("B's own brutto = %+v", l)
	}
}

// plan_tax_purchases amount_eur (R019, §9.84): an estimated line (the order total split evenly)
// takes the invoice's price — the plan previews it, apply stores it as the owner's amount (the
// estimate flag goes, the deduction follows), revert brings the estimate back; the spouse's plan
// on a shared line is skipped (only the owner sets an amount), and bad amounts are refused.
func TestPurchaseToolsAmount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	pay := []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}}
	p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Versandhaus", paid: day(2025, 5, 6), members: pay,
		lines: []lineSpec{{desc: "Fachbuch", amount: "40", cat: LineFortbildung, sub: "books"},
			{desc: "Kalender", amount: "40", cat: LineNone}}})
	book := p.Lines[0].ID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET amount_estimated = true WHERE purchase_id = $1`, p.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	list, err := listPurchasesForAgent(ctx, f.svc, a, ListPurchasesInput{Year: 2025})
	if err != nil || len(list.Lines) != 1 || !slices.Contains(list.Lines[0].Flags, LineFlagEstimated) ||
		!strings.Contains(list.FixHint, "amount_eur") {
		t.Fatalf("list = %+v %v", list.Lines, err)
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
	plan := func(s scope.Scope, in PlanPurchasesInput) (actions.Planned, PurchaseDecideResult) {
		t.Helper()
		params, _, err := planPurchases(ctx, f.svc, s, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(params)
		if err := reg.ValidateParams(ActionPurchaseDecide, raw); err != nil {
			t.Fatalf("params %s: %v", raw, err)
		}
		pl, err := props.Plan(ctx, s, actions.NewProposal{Kind: ActionPurchaseDecide, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		var preview PurchaseDecideResult
		if err := json.Unmarshal(pl.Preview, &preview); err != nil {
			t.Fatal(err)
		}
		return pl, preview
	}
	line := func() PurchaseLineView {
		t.Helper()
		v, err := f.svc.PurchaseLine(ctx, a, book)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}

	pl, preview := plan(a, PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), Decision: "accept",
		AmountEUR: ptr("54.90")}}})
	if preview.Changed != 1 || preview.Changes[0].To == nil || *preview.Changes[0].To.AmountEUR != "54.90" ||
		!preview.Changes[0].To.AmountUser || !preview.Changes[0].From.AmountEstimated {
		t.Fatalf("preview %+v", preview)
	}
	if v := line(); v.Line.AmountUser || !v.Line.AmountEUR.Equal(dec("40")) {
		t.Fatal("the plan changed the line")
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{pl.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v %v", res, err)
	}
	v := line()
	if !v.Line.AmountUser || !v.Line.AmountEUR.Equal(dec("54.90")) || v.Calc.Has(LineFlagEstimated) ||
		v.Line.Decision != DecisionAccepted || v.Calc.Deductible.StringFixed(2) != "54.90" {
		t.Fatalf("after apply: %+v %+v", v.Line, v.Calc)
	}

	// The spouse sees the shared line but cannot set its amount.
	_, pb := plan(b, PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), AmountEUR: ptr("10")}}})
	if pb.Skipped != 1 || pb.Changes[0].Reason != skipForbidden {
		t.Errorf("spouse preview %+v", pb)
	}

	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	v = line()
	if v.Line.AmountUser || !v.Line.AmountEstimated || !v.Line.AmountEUR.Equal(dec("40")) || v.Line.Decision != DecisionPending {
		t.Fatalf("after revert: %+v", v.Line)
	}

	for _, amt := range []string{"-5", "0", "12.345", "abc"} {
		in := PlanPurchasesInput{Year: 2025, Lines: []PlanPurchaseLine{{ID: book.String(), AmountEUR: ptr(amt)}}}
		if _, _, err := planPurchases(ctx, f.svc, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("amount %q: %v", amt, err)
		}
	}
}
