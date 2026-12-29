package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The bulk edit as an MCP plan (§9.67): the preview names each booking's outcome and changes
// nothing; the apply's run is the proposal; the revert is the run's undo; the spouse's private
// bookings are counted as forbidden, never changed.
func TestBulkEditPlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	b := f.account(t, B, "DE02120300000000202051", scope.Private)
	var raws []RawTransaction
	for i := range 3 {
		raws = append(raws, raw(fmt.Sprintf("2026-10-%02d", i+1), "-12.50", "Test Shop", fmt.Sprintf("Order %d", i)))
	}
	f.ingest(t, A, a, raws...)
	f.ingest(t, B, b, raw("2026-10-05", "-7.00", "Other Shop", "B order"))
	mine := f.txs(t, A, TxFilter{AccountID: &a.ID, Limit: 50})
	theirs := f.txs(t, B, TxFilter{AccountID: &b.ID, Limit: 50})
	ids := []uuid.UUID{mine[0].ID, mine[1].ID, mine[2].ID, theirs[0].ID}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(BulkEditAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, A))
	params, _ := json.Marshal(BulkEditParams{IDs: ids, Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}})
	plan, err := props.Plan(ctx, A, actions.NewProposal{Kind: ActionBulkEdit, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	var preview BulkEditActionResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Changed != 3 || preview.Forbidden != 1 ||
		preview.RunID != plan.ID || len(preview.Changes) != 4 {
		t.Fatalf("preview = %s", plan.Preview)
	}
	for _, ch := range preview.Changes {
		if ch.ID == theirs[0].ID && (ch.Outcome != "forbidden" || ch.From != "" || ch.To != "") {
			t.Fatalf("the spouse's booking in the preview: %+v", ch)
		}
	}
	for _, tag := range f.taxTags(t, A, ids[:3]) {
		if tag != "" {
			t.Fatal("the plan changed a booking")
		}
	}
	if runs, _ := f.svc.BulkRuns(ctx, A); len(runs) != 0 {
		t.Fatalf("the plan left a bulk run: %+v", runs)
	}
	res, err := props.ApplyNow(ctx, A, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	for id, tag := range f.taxTags(t, A, ids[:3]) {
		if tag != "werbungskosten" {
			t.Fatalf("%s: %q", id, tag)
		}
	}
	if tags := f.taxTags(t, B, ids[3:]); tags[theirs[0].ID] != "" {
		t.Fatal("A's apply changed B's booking")
	}
	if runs, _ := f.svc.BulkRuns(ctx, A); len(runs) != 1 || runs[0].ID != plan.ID {
		t.Fatalf("runs = %+v", runs)
	}
	// One booking changed by hand since: the revert leaves it.
	f.db.MustExec(t, A, `UPDATE transactions SET tax_tag = 'spende', tax_tag_manual = true WHERE id = $1`, ids[0])
	reverted, err := props.RevertNow(ctx, A, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	tags := f.taxTags(t, A, ids[:3])
	if tags[ids[0]] != "spende" || tags[ids[1]] != "" || tags[ids[2]] != "" {
		t.Fatalf("after revert = %v", tags)
	}
	// The report says what the undo did: two set back, the one changed since left alone.
	if rep := reverted.RevertReport; rep == nil || rep.Reverted != 2 || len(rep.Skipped) != 1 ||
		rep.Skipped[0].Ref != "transaction:"+ids[0].String() || rep.Skipped[0].Reason != actions.SkipChangedSince {
		t.Fatalf("revert report = %+v", reverted.RevertReport)
	}
}

// The spouse reverts the author's bulk edit of shared bookings: the run's items are the author's
// rows, read in the author's scope, while the bookings are set back as the spouse; a booking
// changed since is reported, not counted as reverted.
func TestBulkEditSpouseRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	a := f.account(t, A, "DE89370400440532013000", scope.Household)
	f.ingest(t, A, a, raw("2026-10-01", "-30.00", "Test Shop", "Order 1"), raw("2026-10-02", "-40.00", "Test Shop", "Order 2"))
	mine := f.txs(t, A, TxFilter{AccountID: &a.ID, Limit: 50})
	ids := []uuid.UUID{mine[0].ID, mine[1].ID}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(BulkEditAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	rr, err := refs.NewRegistry(Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	props.UseRefs(rr)
	params, _ := json.Marshal(BulkEditParams{IDs: ids, Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}})
	plan, err := props.Plan(ctx, A, actions.NewProposal{Kind: ActionBulkEdit, Params: params, Origin: actions.OriginChat})
	if err != nil {
		t.Fatal(err)
	}
	// The diff carries the booking's facts for a label in the reader's locale.
	if r := plan.Diff[0]; r.Name != "Test Shop" || r.Date == "" || r.Amount == "" || r.Currency != "EUR" || !r.Shared {
		t.Fatalf("diff row = %+v", r)
	}
	if _, err := props.Approve(ctx, A, plan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, actions.NewExecutor(props, slog.New(slog.NewTextHandler(io.Discard, nil))),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(A), ProposalID: plan.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if tags := f.taxTags(t, B, ids); tags[ids[0]] != "werbungskosten" || tags[ids[1]] != "werbungskosten" {
		t.Fatalf("after apply = %v", tags)
	}
	f.db.MustExec(t, B, `UPDATE transactions SET tax_tag = 'spende', tax_tag_manual = true WHERE id = $1`, ids[1])
	rep, err := props.Revert(ctx, B, plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reverted != 1 || len(rep.Skipped) != 1 || rep.Skipped[0].Ref != "transaction:"+ids[1].String() ||
		rep.Skipped[0].Reason != actions.SkipChangedSince {
		t.Fatalf("spouse's revert report = %+v", rep)
	}
	if tags := f.taxTags(t, A, ids); tags[ids[0]] != "" || tags[ids[1]] != "spende" {
		t.Fatalf("after the spouse's revert = %v", tags)
	}
	if runs, _ := f.svc.BulkRuns(ctx, A); len(runs) != 1 || runs[0].UndoneAt == nil {
		t.Fatalf("the author's run after the spouse's revert = %+v", runs)
	}
}

// The plan's set_category is the correction scope «only these bookings» (§9.66): nothing learned —
// no merchant knowledge, no suggested rule — and a «never guess» merchant stays on the list; the
// old category's tax tag is not carried (the new category's default applies).
func TestBulkEditPlanIsScopeOne(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, a, raw("2026-10-01", "-30.00", "Test Shop", "Order 1"), raw("2026-10-02", "-40.00", "Test Shop", "Order 2"))
	mine := f.txs(t, A, TxFilter{AccountID: &a.ID, Limit: 50})
	f.setTx(t, A, mine[0].ID, `merchant_key = 'testshop', merchant_name = 'Test Shop', category_key = 'work.equipment',
		tax_tag = 'werbungskosten', tax_tag_manual = false`)
	if _, err := f.svc.AddNoAuto(ctx, A, FieldCounterparty, "Test Shop", ""); err != nil {
		t.Fatal(err)
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(BulkEditAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, A))
	ids := []uuid.UUID{mine[0].ID, mine[1].ID}
	params, _ := json.Marshal(BulkEditParams{IDs: ids, Op: BulkOp{Kind: BulkSetCategory, Category: "shopping"}})
	plan, err := props.Plan(ctx, A, actions.NewProposal{Kind: ActionBulkEdit, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := props.ApplyNow(ctx, A, []uuid.UUID{plan.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	for _, id := range ids {
		if cat, src, rev := f.state(t, A, id); cat != "shopping" || src != "user" || rev {
			t.Fatalf("%s = %s %s %v", id, cat, src, rev)
		}
	}
	if tags := f.taxTags(t, A, ids); tags[ids[0]] != string(DefaultTaxTag("shopping")) {
		t.Fatalf("carried tax tag: %v", tags)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM finance_merchants WHERE owner_id = lh_user_id()`); n != 0 {
		t.Fatalf("the plan learned %d merchants", n)
	}
	if n := f.countRows(t, A, `SELECT count(*) FROM finance_rules`); n != 0 {
		t.Fatalf("the plan made %d rules", n)
	}
	if list, err := f.svc.ListNoAuto(ctx, A); err != nil || len(list) != 1 {
		t.Fatalf("never-guess list = %+v, %v", list, err)
	}
	// Planning the same again changes nothing: refused, not an empty card in the queue.
	if _, err := props.Plan(ctx, A, actions.NewProposal{Kind: ActionBulkEdit, Params: params, Origin: actions.OriginMCP,
		OriginRef: ref}); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("a plan that changes nothing: %v", err)
	}
}

func TestPlanFilterToView(t *testing.T) {
	v, err := PlanFilter{From: "2026-01-01", To: "2026-01-31", Direction: "out", Category: ""}.view()
	if err != nil || v.From == nil || v.To == nil || v.Scope != ListAll {
		t.Fatalf("view = %+v, %v", v, err)
	}
	for _, bad := range []PlanFilter{{From: "01.01.2026"}, {Direction: "sideways"}, {AccountID: "x"}, {From: "2026-02-01", To: "2026-01-01"}} {
		if _, err := bad.view(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
