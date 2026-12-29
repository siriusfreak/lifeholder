package finance

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeKlarnaMails serves the owner's Klarna mails.
type fakeKlarnaMails struct {
	owner uuid.UUID
	mails []mailport.KlarnaMail
}

func (f *fakeKlarnaMails) KlarnaMails(_ context.Context, s scope.Scope, from, to time.Time) ([]mailport.KlarnaMail, error) {
	if s.UserID != f.owner {
		return nil, nil
	}
	var out []mailport.KlarnaMail
	for _, m := range f.mails {
		if !m.MailDay.Before(from) && !m.MailDay.After(to) {
			out = append(out, m)
		}
	}
	return out, nil
}

// testJobPlans is the composition root's jobPlans over a test proposals service.
type testJobPlans struct {
	props *actions.Proposals
	ids   []uuid.UUID
}

func (p *testJobPlans) PlanForJob(ctx context.Context, s scope.Scope, in JobPlan) (uuid.UUID, error) {
	np := actions.NewProposal{Kind: in.Kind, Params: in.Params, Origin: actions.OriginRule, Summary: in.Summary, PlanGroup: in.Group}
	if in.MailTaint {
		np.Marks = actions.Provenance{ReadUntrusted: true, MailTaint: true, Sources: []string{"mail"}}
	}
	pl, err := p.props.Plan(ctx, s, np)
	if err == nil {
		p.ids = append(p.ids, pl.ID)
	}
	return pl.ID, err
}

// A Klarna lump debit on the shared account (the stand-in intermediary, klarna_test.go): nothing
// without a splitter; the job plans its split by the owner's «full payment» mails (balance payments
// and a booking naming its shop left out); the plan is mail-tainted, waits
// for the owner, is not made twice; approved, the booking is split with the shops as the owner's
// private item names and the receipts linked; the spouse sees the parts, not the shops; the revert
// undoes both. A debit no set of mails sums to is left to the review with its candidates.
func TestKlarnaSplitPlan(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	acc := f.account(t, A, "DE89370400440532013000", scope.Household)
	f.ingest(t, A, acc,
		raw("2026-01-19", "-451.15", "Klarna Bank AB", "Purchase at Klarna"),
		raw("2026-01-18", "-23.80", "Klarna Bank AB", "Purchase at Beispielsoft"),
		raw("2025-12-16", "-100.00", "Klarna Bank AB", "Purchase at Klarna"))
	var debit, other uuid.UUID
	for _, tx := range f.txs(t, A, TxFilter{AccountID: &acc.ID, Limit: 50}) {
		switch tx.Amount.String() {
		case "-451.15":
			debit = tx.ID
		case "-100":
			other = tx.ID
		}
	}
	src := &fakePayables{}
	rcpt := f.receipts(src, &fakeTasks{})
	mails := &fakeKlarnaMails{owner: A.UserID}
	var receipts []uuid.UUID
	for _, o := range []struct{ shop, amount, ref string }{{"Musterreisen", "389.90", "P1"}, {"Beispiel Software", "48.00", "P2"},
		{"Example Market", "13.25", "P3"}} {
		p := src.add(payable(A, "receipt", o.shop, o.amount, "2026-01-19"))
		receipts = append(receipts, p.ID)
		m := full(o.shop, o.amount, "2026-01-19", o.ref)
		m.ExtractionID = &p.ID
		mails.mails = append(mails.mails, m)
	}
	mails.mails = append(mails.mails,
		klarnaMail(mailport.KlarnaFullPayment, "Muster Kurs", "64.00", "2026-01-19", "B1", "", true),
		full("Beispielsoft", "23.80", "2026-01-18", "BS"),
		full("Lidl", "33.00", "2025-12-16", "L1"), full("Rewe", "12.00", "2025-12-17", "R1"))

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	splits := NewSplitService(f.svc, rcpt)
	reg, err := actions.NewRegistry(KlarnaSplitAction{splits: splits, rcpt: rcpt})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	resolvers, err := refs.NewRegistry(Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	props.UseRefs(resolvers)
	plans := &testJobPlans{props: props}
	k := NewKlarnaService(f.db, mails, plans, discard)
	if st, err := k.Plan(ctx, A); err != nil || st.Debits != 0 || len(plans.ids) != 0 {
		t.Fatalf("without a splitter = %+v, %v", st, err)
	}
	k.UseSplitter(testSplitter{})

	st, err := k.Plan(ctx, A)
	if err != nil {
		t.Fatal(err)
	}
	if st.Debits != 2 || st.Planned != 1 || st.Unmatched != 1 || st.Reasons[LumpNoExactSum] != 1 || len(plans.ids) != 1 {
		t.Fatalf("stats = %+v", st)
	}
	pr, err := props.Get(ctx, A, plans.ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if pr.Status != actions.StatusProposed || pr.Origin != actions.OriginRule || !pr.Provenance.MailTaint ||
		pr.Approval != actions.ApprovalApp || !pr.Shared || pr.PlanGroup != klarnaPlanGroup(debit) {
		t.Fatalf("plan = %+v", pr)
	}
	var params KlarnaSplitParams
	if err := json.Unmarshal(pr.Params, &params); err != nil {
		t.Fatal(err)
	}
	var shops []string
	for _, p := range params.Parts {
		shops = append(shops, p.Shop)
		if p.ReceiptID == nil || !slices.Contains(receipts, *p.ReceiptID) || !splittable(p.Category) {
			t.Fatalf("part = %+v", p)
		}
	}
	slices.Sort(shops)
	if params.TxID != debit || params.Amount != "-451.15" || !slices.Equal(shops, []string{"Beispiel Software", "Example Market", "Musterreisen"}) {
		t.Fatalf("params = %+v", params)
	}
	// The diff: the shared booking's row names no shop; the shops are on the receipts' rows.
	for _, r := range pr.Diff {
		if r.Entity == SubjectTransaction && (r.ID != debit.String() || r.After != "3 parts") {
			t.Fatalf("booking row = %+v", r)
		}
		if r.Entity != SubjectTransaction && r.Shared {
			t.Fatalf("a receipt's row is shared: %+v", r)
		}
	}
	// Nothing changed yet; the spouse sees no part of a plan made from the owner's mail.
	if s, err := splits.TransactionSplit(ctx, A, debit); err != nil || len(s.Parts) != 0 {
		t.Fatalf("the plan split the booking: %+v %v", s, err)
	}
	if _, err := props.Get(ctx, B, pr.ID); err == nil {
		t.Fatal("the spouse reads the plan")
	}
	// Planned once.
	if st, err := k.Plan(ctx, A); err != nil || st.Planned != 0 || st.Open != 1 {
		t.Fatalf("second run = %+v, %v", st, err)
	}
	// The spouse's run finds none of their own.
	if st, err := k.Plan(ctx, B); err != nil || st.Debits != 0 {
		t.Fatalf("spouse's run = %+v, %v", st, err)
	}
	// The review: the split found, and the other debit with its candidates and reason.
	rev, err := k.Review(ctx, A)
	if err != nil || len(rev) != 2 || rev[0].Status != "split_found" || len(rev[0].Orders) != 3 ||
		rev[1].TxID != other.String() || rev[1].Reason != LumpNoExactSum || len(rev[1].Candidates) != 2 {
		t.Fatalf("review = %+v, %v", rev, err)
	}

	// Approve and run it.
	if _, err := props.Approve(ctx, A, pr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, actions.NewExecutor(props, discard), actions.ExecuteArgs{ScopedArgs: jobs.Scoped(A),
		ProposalID: pr.ID}, &river.InsertOpts{MaxAttempts: 1}); err != nil {
		t.Fatal(err)
	}
	if pr, _ = props.Get(ctx, A, pr.ID); pr.Status != actions.StatusExecuted {
		t.Fatalf("status = %s %s", pr.Status, pr.Error)
	}
	mine, err := splits.TransactionSplit(ctx, A, debit)
	if err != nil || len(mine.Parts) != 3 {
		t.Fatalf("split = %+v, %v", mine, err)
	}
	sum := decimal.Zero
	for _, p := range mine.Parts {
		sum = sum.Add(p.Amount)
		if p.Label == "" || p.Source != SplitMail || !slices.Contains(receipts, p.SourceID) || p.LabelShared {
			t.Fatalf("part = %+v", p)
		}
	}
	if !sum.Equal(decimal.RequireFromString("-451.15")) {
		t.Fatalf("sum = %s", sum)
	}
	theirs, err := splits.TransactionSplit(ctx, B, debit)
	if err != nil || len(theirs.Parts) != 3 || !theirs.LabelsHidden {
		t.Fatalf("spouse's split = %+v, %v", theirs, err)
	}
	for _, p := range theirs.Parts {
		if p.Label != "" || p.SourceID != uuid.Nil {
			t.Fatalf("the spouse sees a shop: %+v", p)
		}
	}
	linked, err := rcpt.ForTransaction(ctx, A, debit)
	if err != nil || len(linked) != 3 {
		t.Fatalf("linked receipts = %+v, %v", linked, err)
	}
	// Split now: the debit is no longer one to plan.
	if st, err := k.Plan(ctx, A); err != nil || st.Debits != 1 || st.Planned != 0 {
		t.Fatalf("after the split = %+v, %v", st, err)
	}

	// Revert: the split and the links go.
	if err := props.RequestRevert(ctx, A, pr.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, f.db, actions.NewReverter(props), actions.RevertArgs{ScopedArgs: jobs.Scoped(A), ProposalID: pr.ID},
		nil); err != nil {
		t.Fatal(err)
	}
	if s, err := splits.TransactionSplit(ctx, A, debit); err != nil || len(s.Parts) != 0 {
		t.Fatalf("after the revert = %+v, %v", s, err)
	}
	if linked, err := rcpt.ForTransaction(ctx, A, debit); err != nil || len(linked) != 0 {
		t.Fatalf("links after the revert = %+v, %v", linked, err)
	}
	// Reverted by the person: not planned again.
	if st, err := k.Plan(ctx, A); err != nil || st.Planned != 0 {
		t.Fatalf("after the revert = %+v, %v", st, err)
	}
	if _, err := props.Get(ctx, A, uuid.New()); !errors.Is(err, actions.ErrNotFound) {
		t.Fatal(err)
	}
}
