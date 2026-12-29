package finance

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestReceiptResolvePlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "TEST MARKET 1", ""), raw("2026-03-11", "-23.45", "TEST MARKET 2", ""))
	src := &fakePayables{}
	rc := src.add(payable(A, "receipt", "Test Market", "23.45", "2026-03-10"))
	svc := f.receipts(src, &fakeTasks{})
	mustMatch(t, svc, A)
	before, err := svc.Get(ctx, A, rc.ID)
	if err != nil {
		t.Fatal(err)
	}
	txs := f.txs(t, A, TxFilter{})
	pick := txs[0].ID

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(ReceiptResolveAction{r: svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, A))
	params, _ := json.Marshal(ReceiptResolveParams{Items: []ReceiptResolveItem{{ReceiptID: rc.ID, Action: ResolveMatch, TxIDs: []uuid.UUID{pick}}}})
	plan, err := props.Plan(ctx, A, actions.NewProposal{Kind: ActionReceiptResolve, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Get(ctx, A, rc.ID); got.Status != before.Status || len(got.Links) != len(before.Links) {
		t.Fatal("the plan decided the receipt")
	}
	queued := len(jobsOf[MatchReceiptsArgs](f.jobs))
	if res, err := props.ApplyNow(ctx, A, []uuid.UUID{plan.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	got, _ := svc.Get(ctx, A, rc.ID)
	if got.Status != ReceiptMatched || !got.Manual || len(got.Links) != 1 || got.Links[0].ID != pick {
		t.Fatalf("after apply: %+v", got)
	}
	// The decision queued the matcher run that closes the invoice's to-do, as the page does.
	if n := len(jobsOf[MatchReceiptsArgs](f.jobs)); n <= queued {
		t.Fatalf("matcher runs queued = %d, before the apply %d", n, queued)
	}
	events := len(f.eventPayloads(t, A, rc.ID, KindReceiptMatched))
	if _, err := props.RevertNow(ctx, A, plan.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx, A, rc.ID)
	if got.Status != before.Status || got.Manual != before.Manual || len(got.Links) != len(before.Links) {
		t.Fatalf("after revert: %+v, before %+v", got, before)
	}
	// Tax and subscriptions hear of the restored verdict.
	evs := f.eventPayloads(t, A, rc.ID, KindReceiptMatched)
	if len(evs) != events+1 || evs[len(evs)-1]["status"] != before.Status {
		t.Fatalf("revert events = %+v (had %d), before %s", evs, events, before.Status)
	}

	// The spouse decides nothing on A's receipt, shared or not.
	src.share(rc.ID, scope.Household)
	if _, err := props.Plan(ctx, B, actions.NewProposal{Kind: ActionReceiptResolve, Params: params, Origin: actions.OriginMCP, OriginRef: ref}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("B planned on A's receipt: %v", err)
	}
}

func TestFinanceReviewIsOwnAndMailFree(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "TEST MARKET 1", ""), raw("2026-03-11", "-23.45", "TEST MARKET 2", ""),
		raw("2026-03-12", "-5.00", "Corner Kiosk", ""))
	src := &fakePayables{}
	rc := src.add(payable(A, "receipt", "Test Market", "23.45", "2026-03-10"))
	svc := f.receipts(src, &fakeTasks{})
	mustMatch(t, svc, A)
	m := &Module{svc: f.svc, rcpt: svc}
	// The categories area lists the bookings waiting for a category (the review queue).
	kiosk, _ := byCounterparty(f.txs(t, A, TxFilter{}), "Corner Kiosk")
	f.markInReview(t, A, "", kiosk.ID)

	out, err := m.Review(ctx, A, "", ReceiptQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Receipts) != 1 || out.Receipts[0].ID != rc.ID.String() || len(out.Receipts[0].Candidates) != 2 ||
		out.Receipts[0].Fix[0].Tool != ToolPlanReceiptResolution || out.ReceiptsTotal != 1 {
		t.Fatalf("A's review = %+v", out.Receipts)
	}
	// Filters and paging.
	for _, c := range []struct {
		q          ReceiptQuery
		n, total   int
		wantStatus string
	}{
		{ReceiptQuery{HasCandidates: true}, 1, 1, ReceiptUnmatched},
		{ReceiptQuery{Reason: ReasonCash}, 0, 0, ""},
		{ReceiptQuery{Offset: 1}, 0, 1, ""},
		{ReceiptQuery{Status: ReceiptMatched}, 0, 0, ""},
	} {
		got, err := m.Review(ctx, A, "receipts", c.q)
		if err != nil || len(got.Receipts) != c.n || got.ReceiptsTotal != c.total ||
			(c.n > 0 && got.Receipts[0].Status != c.wantStatus) {
			t.Errorf("review %+v = %d of %d, %v", c.q, len(got.Receipts), got.ReceiptsTotal, err)
		}
	}
	if _, err := m.Review(ctx, A, "receipts", ReceiptQuery{Status: "bogus"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bogus status: %v", err)
	}
	cats := categoriesOut()
	if len(cats.Categories) != len(Categories) || len(cats.TaxTags) != len(AllTaxTags) || cats.TaxTags[0].Meaning == "" {
		t.Errorf("list_categories = %d categories, %+v", len(cats.Categories), cats.TaxTags)
	}
	if err := (BulkOp{Kind: BulkSetTaxTag, TaxTag: "bogus"}).validate(); err == nil || !strings.Contains(err.Error(), string(TagSpende)) {
		t.Errorf("tax tag error names no valid tag: %v", err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "Ihr Einkauf") || strings.Contains(string(b), "beleg.pdf") {
		t.Fatalf("mail fields in the review: %s", b)
	}
	// The receipt output's fields are the extraction's only.
	fields := []string{}
	rt := reflect.TypeOf(ReviewReceipt{})
	for i := range rt.NumField() {
		fields = append(fields, rt.Field(i).Tag.Get("json"))
	}
	for _, fld := range fields {
		if strings.Contains(fld, "subject") || strings.Contains(fld, "sender") || strings.Contains(fld, "email") {
			t.Fatalf("receipt field %q", fld)
		}
	}
	if len(out.Uncategorized) == 0 || out.Uncategorized[0].Fix[0].Tool != ToolPlanTransactionsEdit {
		t.Fatalf("uncategorized = %+v", out.Uncategorized)
	}
	// B sees none of A's receipts, even shared.
	src.share(rc.ID, scope.Household)
	ob, err := m.Review(ctx, B, "receipts", ReceiptQuery{})
	if err != nil || len(ob.Receipts) != 0 {
		t.Fatalf("B's review = %+v, %v", ob.Receipts, err)
	}
	if _, err := m.Explain(ctx, B, rc.ID.String()); err == nil {
		t.Fatal("B explained A's receipt")
	}
	ex, err := m.Explain(ctx, A, rc.ID.String())
	if err != nil || ex.WindowFrom == "" || ex.Thresholds["ambiguity_gap"] == 0 || ex.Why == "" {
		t.Fatalf("explain = %+v, %v", ex, err)
	}
	h, err := f.svc.Health(ctx, A)
	if err != nil || len(h.Accounts) != 1 || h.Accounts[0].Transactions != 3 || h.Accounts[0].FirstBooking != "2026-03-11" {
		t.Fatalf("health = %+v, %v", h, err)
	}
	if _, err := m.Review(ctx, A, "bogus", ReceiptQuery{}); err == nil {
		t.Fatal("unknown area accepted")
	}
}
