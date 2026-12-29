package finance

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakePayables stands in for mail's reader with mail's visibility rules: own extractions and the
// other member's shared ones; the source email's fields only for its owner.
type fakePayables struct {
	mu    sync.Mutex
	items []mailport.Payable
	hints map[uuid.UUID]string
}

func (f *fakePayables) add(p mailport.Payable) mailport.Payable {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.ID == uuid.Nil {
		p.ID = uuid.New()
	}
	if p.Visibility == "" {
		p.Visibility = scope.Private
	}
	if p.Currency == "" {
		p.Currency = "EUR"
	}
	email := uuid.New()
	p.EmailID, p.EmailSubject = &email, "Ihr Einkauf bei "+p.Merchant
	p.Documents = []mailport.PayableDocument{{ID: uuid.New(), Filename: "beleg.pdf"}}
	f.items = append(f.items, p)
	return p
}

func (f *fakePayables) share(id uuid.UUID, v scope.Visibility) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.items {
		if f.items[i].ID == id {
			f.items[i].Visibility = v
		}
	}
}

func (f *fakePayables) Payables(_ context.Context, s scope.Scope, flt mailport.PayableFilter) ([]mailport.Payable, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []mailport.Payable
	for _, p := range f.items {
		mine := p.OwnerID == s.UserID
		switch {
		case !mine && p.Visibility != scope.Household, flt.OwnOnly && !mine,
			flt.IDs != nil && !slices.Contains(flt.IDs, p.ID), flt.Kinds != nil && !slices.Contains(flt.Kinds, p.Kind):
			continue
		}
		if !mine {
			p.EmailID, p.EmailSubject, p.Documents, p.MailDate, p.DueOn = nil, "", nil, nil, nil
		} else if flt.WithHints {
			p.PaymentHint = f.hints[p.ID]
		}
		out = append(out, p)
	}
	return out, nil
}

// fakeTasks records the to-dos and honours the dedupe key like the tasks module.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
	calls  int
}

func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.tasks[key]; !ok || f.closed[key] {
		return false, nil
	}
	if f.closed == nil {
		f.closed = map[string]bool{}
	}
	f.closed[key] = true
	return true, nil
}

// remove is the owner deleting a to-do.
func (f *fakeTasks) remove(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.tasks, key)
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.tasks == nil {
		f.tasks = map[string]tasksport.NewTask{}
	}
	if _, ok := f.tasks[t.DedupeKey]; ok {
		return uuid.Nil, false, nil
	}
	f.tasks[t.DedupeKey] = t
	return uuid.New(), true, nil
}

func (f *fixture) receipts(src *fakePayables, tasks *fakeTasks) *ReceiptService {
	return NewReceiptService(f.db, f.outbox, f.jobs, src, tasks, f.clock, time.UTC, discard)
}

func payable(owner scope.Scope, kind, merchant, total, date string) mailport.Payable {
	d := day(date)
	return mailport.Payable{OwnerID: owner.UserID, Kind: kind, Merchant: merchant, Total: decimal.RequireFromString(total),
		OccurredOn: &d, CreatedAt: t0}
}

func mustMatch(t *testing.T, svc *ReceiptService, s scope.Scope) int {
	t.Helper()
	n, err := svc.Match(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func linkCount(t *testing.T, f *fixture, s scope.Scope, extraction uuid.UUID) (links, verdicts int) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		if err := tx.QueryRow(context.Background(), `SELECT count(*) FROM evidence_links WHERE from_id = $1`, extraction).Scan(&links); err != nil {
			return err
		}
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM finance_receipt_matches WHERE extraction_id = $1`,
			extraction).Scan(&verdicts)
	})
	if err != nil {
		t.Fatal(err)
	}
	return links, verdicts
}

// TestReceiptPrivacy: A's private receipt matches a booking on the shared account. The spouse sees
// the booking but neither the link nor the verdict nor any count of it — until A shares the
// receipt, and then without anything from A's email.
func TestReceiptPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""), raw("2026-03-12", "-10.00", "LIDL", ""))
	src := &fakePayables{}
	rA := src.add(payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10"))
	rB := src.add(payable(B, "receipt", "Lidl", "10.00", "2026-03-12"))
	svc := f.receipts(src, &fakeTasks{})
	if n := mustMatch(t, svc, A); n != 1 {
		t.Fatalf("A's run changed %d verdicts", n)
	}
	mustMatch(t, svc, B)

	rewe, _ := byCounterparty(f.txs(t, A, TxFilter{}), "REWE SAGT DANKE")
	if rewe.ReceiptCount != 1 {
		t.Fatalf("owner's receipt count: %d", rewe.ReceiptCount)
	}
	got, err := svc.ForTransaction(ctx, A, rewe.ID)
	if err != nil || len(got) != 1 || got[0].ID != rA.ID || got[0].EmailID == nil || got[0].Status != ReceiptMatched {
		t.Fatalf("owner's drawer: %+v %v", got, err)
	}

	// The spouse: the booking yes, the private receipt no — not even as a count.
	spouseView, _ := byCounterparty(f.txs(t, B, TxFilter{}), "REWE SAGT DANKE")
	if spouseView.ID != rewe.ID || spouseView.ReceiptCount != 0 {
		t.Fatalf("spouse sees the shared booking with %d receipts", spouseView.ReceiptCount)
	}
	if got, err := svc.ForTransaction(ctx, B, rewe.ID); err != nil || len(got) != 0 {
		t.Fatalf("spouse's drawer: %+v %v", got, err)
	}
	list, err := svc.List(ctx, B, ReceiptFilter{})
	if err != nil || len(list.Items) != 1 || list.Items[0].ID != rB.ID || list.Counts.Matched != 1 {
		t.Fatalf("spouse's list: %+v %v", list, err)
	}
	if _, err := svc.Get(ctx, B, rA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse got A's private receipt: %v", err)
	}
	if links, verdicts := linkCount(t, f, B, rA.ID); links != 0 || verdicts != 0 {
		t.Fatalf("spouse sees %d links, %d verdicts of A's private receipt", links, verdicts)
	}
	if _, err := svc.Candidates(ctx, B, rA.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse asked for candidates of A's receipt: %v", err)
	}

	// A shares the receipt (mail's share use case runs the hook in its transaction).
	src.share(rA.ID, scope.Household)
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return ReceiptDerived{}.SetExtractionVisibility(ctx, tx, rA.ID, scope.Household)
	}); err != nil {
		t.Fatal(err)
	}
	got, err = svc.ForTransaction(ctx, B, rewe.ID)
	if err != nil || len(got) != 1 || got[0].Status != ReceiptMatched || got[0].EmailID != nil || len(got[0].Documents) != 0 {
		t.Fatalf("spouse's drawer after sharing: %+v %v", got, err)
	}
	if spouseView, _ = byCounterparty(f.txs(t, B, TxFilter{}), "REWE SAGT DANKE"); spouseView.ReceiptCount != 1 {
		t.Fatalf("after sharing the spouse counts %d", spouseView.ReceiptCount)
	}
	// Only the owner decides.
	if _, err := svc.Unlink(ctx, B, rA.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse unlinked A's receipt: %v", err)
	}
	if _, err := svc.MarkPaidOther(ctx, B, rA.ID, PaidCash); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse marked A's receipt: %v", err)
	}
	// Unsharing takes it away again.
	src.share(rA.ID, scope.Private)
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return ReceiptDerived{}.SetExtractionVisibility(ctx, tx, rA.ID, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if links, verdicts := linkCount(t, f, B, rA.ID); links != 0 || verdicts != 0 {
		t.Fatalf("after unsharing the spouse sees %d links, %d verdicts", links, verdicts)
	}
}

// TestReceiptManualDecisions: unlink, paid otherwise, back to automatic, manual match; the matcher
// respects what a person decided and a second run writes nothing.
func TestReceiptManualDecisions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	acct := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, acct, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""), raw("2026-03-11", "-23.40", "EDEKA", ""),
		raw("2026-06-01", "-1.00", "Kiosk", ""))
	src := &fakePayables{}
	r := src.add(payable(A, "receipt", "REWE", "23.45", "2026-03-10"))
	svc := f.receipts(src, nil)
	mustMatch(t, svc, A)
	if n := mustMatch(t, svc, A); n != 0 {
		t.Fatalf("second run changed %d", n)
	}
	got, err := svc.Get(ctx, A, r.ID)
	if err != nil || got.Status != ReceiptMatched || len(got.Links) != 1 {
		t.Fatalf("auto match: %+v %v", got, err)
	}
	rewe := got.Links[0].ID

	// Unlink: removed and stays removed.
	if got, err = svc.Unlink(ctx, A, r.ID); err != nil || got.Status != ReceiptUnmatched || got.Reason != ReasonUnlinked || !got.Manual {
		t.Fatalf("unlink: %+v %v", got, err)
	}
	mustMatch(t, svc, A)
	if got, _ = svc.Get(ctx, A, r.ID); got.Status != ReceiptUnmatched || len(got.Links) != 0 {
		t.Fatalf("the matcher re-linked an unlinked receipt: %+v", got)
	}

	// Candidates: the REWE booking first.
	cands, err := svc.Candidates(ctx, A, r.ID)
	if err != nil || len(cands) < 2 || cands[0].ID != rewe {
		t.Fatalf("candidates: %+v %v", cands, err)
	}

	// Paid otherwise, then back to automatic.
	if got, err = svc.MarkPaidOther(ctx, A, r.ID, PaidCash); err != nil || got.Status != ReceiptPaidOther || got.PaidMethod != PaidCash {
		t.Fatalf("paid other: %+v %v", got, err)
	}
	mustMatch(t, svc, A)
	if got, _ = svc.Get(ctx, A, r.ID); got.Status != ReceiptPaidOther {
		t.Fatalf("the matcher overrode «paid otherwise»: %+v", got)
	}
	if got, err = svc.Unlink(ctx, A, r.ID); err != nil || got.Status != ReceiptUnmatched || got.Manual {
		t.Fatalf("back to automatic: %+v %v", got, err)
	}
	if len(jobsOf[MatchReceiptsArgs](f.jobs)) == 0 {
		t.Fatal("going back to automatic queued no matching run")
	}
	mustMatch(t, svc, A)
	if got, _ = svc.Get(ctx, A, r.ID); got.Status != ReceiptMatched {
		t.Fatalf("automatic again: %+v", got)
	}

	// A manual match to the EDEKA booking (the person knows better) sticks.
	edeka := cands[1].ID
	if got, err = svc.MatchManually(ctx, A, r.ID, []uuid.UUID{edeka}); err != nil || got.Status != ReceiptMatched || !got.Manual ||
		len(got.Links) != 1 || got.Links[0].ID != edeka {
		t.Fatalf("manual match: %+v %v", got, err)
	}
	mustMatch(t, svc, A)
	if got, _ = svc.Get(ctx, A, r.ID); len(got.Links) != 1 || got.Links[0].ID != edeka {
		t.Fatalf("the matcher replaced a manual match: %+v", got)
	}
	if _, err := svc.MatchManually(ctx, A, r.ID, []uuid.UUID{uuid.New()}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("matched to an invisible transaction: %v", err)
	}

	// The list filters by status, kind and text; counts ignore the status filter.
	list, err := svc.List(ctx, A, ReceiptFilter{Status: ReceiptUnmatched})
	if err != nil || len(list.Items) != 0 || list.Counts.Matched != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if list, _ = svc.List(ctx, A, ReceiptFilter{Query: "rewe", Kind: "receipt"}); len(list.Items) != 1 {
		t.Fatalf("search: %+v", list)
	}
	if list, _ = svc.List(ctx, A, ReceiptFilter{From: dayPtr("2026-04-01")}); len(list.Items) != 0 {
		t.Fatalf("period: %+v", list)
	}
}

// TestInvoiceTasks: an invoice awaiting payment gets one «pay by» to-do however often matching
// runs; a direct debit gets none; once paid nothing new is created.
func TestInvoiceTasks(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	acct := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, acct, raw("2026-11-01", "-1.00", "Kiosk", ""))
	src := &fakePayables{hints: map[uuid.UUID]string{}}
	inv := payable(A, "invoice", "Hausverwaltung Schulz", "310.00", "2026-11-15")
	inv.DueOn = dayPtr("2026-12-01")
	inv = src.add(inv)
	debit := payable(A, "invoice", "Vodafone", "39.99", "2026-11-16")
	debit.DueOn = dayPtr("2026-11-30")
	debit = src.add(debit)
	src.hints[debit.ID] = mailport.HintDebit
	tasks := &fakeTasks{}
	svc := f.receipts(src, tasks)
	mustMatch(t, svc, A)
	mustMatch(t, svc, A)
	if len(tasks.tasks) != 1 {
		t.Fatalf("tasks: %+v", tasks.tasks)
	}
	task, ok := tasks.tasks["finance.invoice:"+inv.ID.String()]
	if !ok || task.Title != "Оплатить Hausverwaltung Schulz до 01.12.2026" || task.Due == nil ||
		task.SourceKind != SubjectExtraction || task.SourceID != inv.ID {
		t.Fatalf("task: %+v", task)
	}
	got, _ := svc.Get(context.Background(), A, inv.ID)
	if got.Status != ReceiptAwaiting {
		t.Fatalf("status: %+v", got)
	}

	// The to-do is private even for a shared invoice: it would not follow an unshare (§9.11).
	shared := payable(A, "invoice", "Stadtwerke", "120.00", "2026-11-15")
	shared.DueOn, shared.Visibility = dayPtr("2026-12-05"), scope.Household
	shared = src.add(shared)
	mustMatch(t, svc, A)
	if task := tasks.tasks["finance.invoice:"+shared.ID.String()]; task.Title == "" || task.Visibility != scope.Private {
		t.Fatalf("shared invoice's to-do: %+v", task)
	}

	// A to-do the owner deleted is not created again by later runs.
	key := "finance.invoice:" + inv.ID.String()
	tasks.remove(key)
	mustMatch(t, svc, A)
	if _, ok := tasks.tasks[key]; ok {
		t.Fatal("a deleted to-do came back")
	}

	// Paid otherwise: the to-do is closed, once.
	if _, err := svc.MarkPaidOther(context.Background(), A, shared.ID, PaidOther); err != nil {
		t.Fatal(err)
	}
	if !tasks.closed["finance.invoice:"+shared.ID.String()] {
		t.Fatal("the paid invoice's to-do stayed open")
	}
	calls := tasks.calls
	mustMatch(t, svc, A)
	if tasks.calls != calls {
		t.Fatalf("a later run created to-dos again: %d → %d", calls, tasks.calls)
	}
}

// TestReceiptLinkVisibilityHeals: links stored with a stale visibility (a run that raced an unshare
// before the share hook took the matching lock) are rewritten by the next run, so the spouse loses
// the link and the count of A's private receipt.
func TestReceiptLinkVisibilityHeals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""))
	src := &fakePayables{}
	r := src.add(payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10"))
	svc := f.receipts(src, &fakeTasks{})
	mustMatch(t, svc, A)
	// The stale state: verdict and link as if the receipt were still shared.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE finance_receipt_matches SET visibility = 'household' WHERE extraction_id = $1`, r.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'household' WHERE from_id = $1`, r.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if links, _ := linkCount(t, f, B, r.ID); links != 1 {
		t.Fatalf("setup: spouse sees %d links", links)
	}
	mustMatch(t, svc, A)
	if links, verdicts := linkCount(t, f, B, r.ID); links != 0 || verdicts != 0 {
		t.Fatalf("after the next run the spouse sees %d links, %d verdicts", links, verdicts)
	}
	if v, _ := byCounterparty(f.txs(t, B, TxFilter{}), "REWE SAGT DANKE"); v.ReceiptCount != 0 {
		t.Fatalf("spouse counts %d receipts", v.ReceiptCount)
	}
	// The same for a manual decision.
	tx, _ := byCounterparty(f.txs(t, A, TxFilter{}), "REWE SAGT DANKE")
	if _, err := svc.MatchManually(ctx, A, r.ID, []uuid.UUID{tx.ID}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'household' WHERE from_id = $1`, r.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	mustMatch(t, svc, A)
	if links, _ := linkCount(t, f, B, r.ID); links != 0 {
		t.Fatalf("manual link: spouse sees %d links", links)
	}
}

// TestShareHookWaitsForMatching: the share hook takes the owner's matching lock, so it cannot slip
// between a run's read of the extractions and its writes.
func TestShareHookWaitsForMatching(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		_ = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			if err := lockMatching(ctx, tx, A.UserID); err != nil {
				return err
			}
			close(locked)
			<-release
			return nil
		})
	}()
	<-locked
	go func() {
		done <- f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			return ReceiptDerived{}.SetExtractionVisibility(ctx, tx, uuid.New(), scope.Private)
		})
	}()
	select {
	case err := <-done:
		t.Fatalf("the hook did not wait for the matching lock: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestReceiptVanished: a person's decision on an extraction that is gone is removed with its
// links, so the booking no longer counts a receipt.
func TestReceiptVanished(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	acct := f.account(t, A, "DE02120300000000202051", scope.Private)
	f.ingest(t, A, acct, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""))
	src := &fakePayables{}
	r := src.add(payable(A, "receipt", "Bäckerei", "3.10", "2026-03-10"))
	svc := f.receipts(src, nil)
	tx, _ := byCounterparty(f.txs(t, A, TxFilter{}), "REWE SAGT DANKE")
	if _, err := svc.MatchManually(ctx, A, r.ID, []uuid.UUID{tx.ID}); err != nil {
		t.Fatal(err)
	}
	src.mu.Lock()
	src.items = nil
	src.mu.Unlock()
	mustMatch(t, svc, A)
	if links, verdicts := linkCount(t, f, A, r.ID); links != 0 || verdicts != 0 {
		t.Fatalf("left behind: %d links, %d verdicts", links, verdicts)
	}
	if v, _ := byCounterparty(f.txs(t, A, TxFilter{}), "REWE SAGT DANKE"); v.ReceiptCount != 0 {
		t.Fatalf("count: %d", v.ReceiptCount)
	}
}

// TestReceiptHandler: a mail extraction queues its owner's matching; a booking on a shared account
// queues every member's (each in their own scope); a private booking only its owner's.
func TestReceiptHandler(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := &ReceiptHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	A, B := f.hh.A, f.hh.B
	scopes := func() []scope.Scope {
		var out []scope.Scope
		for _, j := range jobsOf[MatchReceiptsArgs](f.jobs) {
			out = append(out, j.Scope())
		}
		f.jobs.mu.Lock()
		f.jobs.args = nil
		f.jobs.mu.Unlock()
		return out
	}
	ev := func(kind string, owner scope.Scope, vis scope.Visibility) events.Event {
		return events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID, Visibility: vis, SubjectID: uuid.New()}
	}
	if err := h.HandleEvent(ctx, ev("mail.receipt_extracted", B, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 1 || got[0] != B {
		t.Fatalf("receipt extracted: %v", got)
	}
	if err := h.HandleEvent(ctx, ev(KindTxImported, A, scope.Household)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 2 || !slices.Contains(got, A) || !slices.Contains(got, B) {
		t.Fatalf("shared booking: %v", got)
	}
	if err := h.HandleEvent(ctx, ev(KindTxImported, A, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 1 || got[0] != A {
		t.Fatalf("private booking: %v", got)
	}
	if err := h.HandleEvent(ctx, ev("mail.offer_extracted", A, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := scopes(); len(got) != 0 {
		t.Fatalf("an offer queued matching: %v", got)
	}
}

// TestNewerInput: a booking or receipt that arrives while a run works makes the job run again.
func TestNewerInput(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	acct := f.account(t, A, "DE02120300000000202051", scope.Private)
	src := &fakePayables{}
	svc := f.receipts(src, nil)
	_, start, err := svc.match(ctx, A)
	if err != nil {
		t.Fatal(err)
	}
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || newer {
		t.Fatalf("nothing new: %v %v", newer, err)
	}
	f.ingest(t, A, acct, raw("2026-03-11", "-23.45", "REWE", ""))
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || !newer {
		t.Fatalf("a new booking: %v %v", newer, err)
	}
	_, start, _ = svc.match(ctx, A)
	p := payable(A, "receipt", "REWE", "23.45", "2026-03-10")
	p.CreatedAt = start.Add(time.Second)
	p = src.add(p)
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || !newer {
		t.Fatalf("a new receipt: %v %v", newer, err)
	}
	// A receipt reset to automatic while the job ran (its request collapsed into the running job):
	// no verdict yet.
	src.mu.Lock()
	src.items[0].CreatedAt = t0
	src.mu.Unlock()
	_, start, _ = svc.match(ctx, A)
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || newer {
		t.Fatalf("all matched: %v %v", newer, err)
	}
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM finance_receipt_matches WHERE extraction_id = $1`, p.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || !newer {
		t.Fatalf("a receipt without a verdict: %v %v", newer, err)
	}
	// An account shared or unshared meanwhile.
	_, start, _ = svc.match(ctx, A)
	if _, err := f.svc.UpdateAccount(ctx, A, acct.ID, AccountPatch{Visibility: new(scope.Household)}); err != nil {
		t.Fatal(err)
	}
	if newer, err := svc.NewerInput(ctx, A, start); err != nil || !newer {
		t.Fatalf("an account shared: %v %v", newer, err)
	}
}
