package payroll

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeBookings stands in for finance/port.Bookings; it ignores the scope (the tests choose what each
// member would see).
type fakeBookings struct {
	byUser map[uuid.UUID][]finport.Booking
}

func (f fakeBookings) Bookings(_ context.Context, s scope.Scope, flt finport.BookingFilter) ([]finport.Booking, error) {
	var out []finport.Booking
	for _, b := range f.byUser[s.UserID] {
		if b.OwnerID == uuid.Nil {
			b.OwnerID = s.UserID
		}
		if flt.Since.IsZero() || !b.BookingDate.Before(flt.Since) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

func (f *fixture) salaryLinks(t *testing.T, s scope.Scope) map[uuid.UUID]string {
	t.Helper()
	out := map[uuid.UUID]string{}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT to_id, visibility FROM evidence_links
			WHERE from_kind = 'payslip' AND to_kind = 'transaction' AND role = 'salary'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var vis string
			if err := rows.Scan(&id, &vis); err != nil {
				return err
			}
			out[id] = vis
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func statuses(ms []port.SalaryMatch) map[string]port.SalaryMatch {
	out := map[string]port.SalaryMatch{}
	for _, m := range ms {
		out[m.Period.Format("2006-01")+"|"+m.Status] = m
	}
	return out
}

func TestSalaryMatchingStored(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	// September on a shared account, exact; October on A's private account, 120 € short; and a
	// separate bonus in October's window from the employer's IBAN.
	sepTx := credit("2026-09-29", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt 09/2026")
	sepTx.Shared = true
	octTx := credit("2026-10-30", "3525.78", "Muster Software GmbH", employerIBAN, "Gehalt 10/2026")
	bonusTx := credit("2026-11-05", "800.00", "Muster Software GmbH", employerIBAN, "Bonus")
	bank := fakeBookings{byUser: map[uuid.UUID][]finport.Booking{
		A.UserID: append(coverage("2026-08-01", "2026-11-19"), sepTx, octTx, bonusTx),
	}}
	f.svc.WithBookings(bank)

	sepDoc := addDocument(t, f.db, A, scope.Household, "payslip", strings.Replace(datevPayslip, "Oktober 2026", "September 2026", 1))
	octDoc := addDocument(t, f.db, A, scope.Private, "payslip", datevPayslip)
	var octSlip uuid.UUID
	for _, doc := range []uuid.UUID{sepDoc, octDoc} {
		res, err := f.svc.ParseDocument(ctx, A, doc)
		if err != nil {
			t.Fatal(err)
		}
		octSlip = res.RecordID
	}
	// Importing a payslip queues the owner's matching run.
	if jobs := f.jobs.salaryJobs(); len(jobs) == 0 || jobs[0].UserID != A.UserID {
		t.Fatalf("salary jobs = %+v", jobs)
	}

	run, err := f.svc.MatchSalaries(ctx, A)
	if err != nil {
		t.Fatal(err)
	}
	if run.Payslips != 2 || run.Matched != 1 || run.Problems != 1 || run.Extra != 1 || run.Changed != 3 {
		t.Errorf("run = %+v", run)
	}
	ms, err := f.svc.SalaryMatches(ctx, A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	st := statuses(ms)
	if m, ok := st["2026-09|matched"]; !ok || m.TransactionID != sepTx.ID || m.Visibility != scope.Household || m.DocumentID != sepDoc {
		t.Errorf("september = %+v", m)
	}
	if m, ok := st["2026-10|differs"]; !ok || m.TransactionID != octTx.ID || m.Visibility != scope.Private ||
		!m.Received.Equal(d("3525.78")) || !m.Expected.Equal(d("3645.78")) {
		t.Errorf("october = %+v", m)
	}
	if m, ok := st["2026-11|extra"]; !ok || m.PayslipID != uuid.Nil || !m.Bonus || m.Visibility != scope.Private {
		t.Errorf("extra = %+v (%v)", m, st)
	}
	if links := f.salaryLinks(t, A); len(links) != 2 || links[sepTx.ID] != "household" || links[octTx.ID] != "private" {
		t.Errorf("links = %v", links)
	}
	key := salaryTaskKey(octSlip, 1)
	if task, ok := f.tasks.tasks[key]; !ok || !strings.Contains(task.Title, "Зарплата не совпадает") ||
		!strings.Contains(task.Notes, "3.525,78 €") || task.Visibility != scope.Private {
		t.Errorf("task = %+v", f.tasks.tasks)
	}
	if kinds := f.eventKinds(t, A); !slices.Contains(kinds, KindSalaryChecked) {
		t.Errorf("events = %v", kinds)
	}

	// The spouse sees the shared match only, and nothing about the private credit.
	ms, _ = f.svc.SalaryMatches(ctx, B, 2026)
	if len(ms) != 1 || ms[0].Status != port.SalaryMatched || ms[0].TransactionID != sepTx.ID {
		t.Errorf("spouse matches = %+v", ms)
	}
	if ms, _ := f.svc.SalaryForTransactions(ctx, B, []uuid.UUID{octTx.ID, bonusTx.ID}); len(ms) != 0 {
		t.Errorf("spouse sees private credits: %+v", ms)
	}
	if links := f.salaryLinks(t, B); len(links) != 1 {
		t.Errorf("spouse links = %v", links)
	}
	if ms, _ := f.svc.SalaryForTransactions(ctx, A, []uuid.UUID{octTx.ID}); len(ms) != 1 || ms[0].Status != port.SalaryDiffers {
		t.Errorf("transaction view = %+v", ms)
	}

	// A second run changes nothing.
	if run, err := f.svc.MatchSalaries(ctx, A); err != nil || run.Changed != 0 {
		t.Errorf("rerun = %+v %v", run, err)
	}

	// «It is fine»: dismissed by hand, the to-do closes and the matcher keeps the decision.
	if err := f.svc.SetSalary(ctx, A, octSlip, SalaryDismiss, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	if !f.tasks.closed[key] {
		t.Error("task not closed")
	}
	ms, _ = f.svc.SalaryForTransactions(ctx, A, []uuid.UUID{octTx.ID})
	if len(ms) != 1 || ms[0].Status != port.SalaryDismissed || !ms[0].Manual {
		t.Errorf("dismissed = %+v", ms)
	}
	// The spouse cannot decide on A's payslip.
	if err := f.svc.SetSalary(ctx, B, octSlip, SalaryDismiss, uuid.Nil); err == nil {
		t.Error("spouse dismissed A's payslip")
	}
	// Back to the matcher.
	if err := f.svc.SetSalary(ctx, A, octSlip, SalaryAuto, uuid.Nil); err != nil {
		t.Fatal(err)
	}
	ms, _ = f.svc.SalaryForTransactions(ctx, A, []uuid.UUID{octTx.ID})
	if len(ms) != 1 || ms[0].Status != port.SalaryDiffers || ms[0].Manual {
		t.Errorf("auto = %+v", ms)
	}
	// The problem is back after the first to-do was closed: a new to-do (a new episode), not none.
	if _, ok := f.tasks.tasks[salaryTaskKey(octSlip, 2)]; !ok {
		t.Errorf("no to-do after «auto»: %v", f.tasks.tasks)
	}
	if run, err := f.svc.MatchSalaries(ctx, A); err != nil || len(f.tasks.tasks) != 2 {
		t.Errorf("rerun = %+v %v, tasks %v", run, err, f.tasks.tasks)
	}
	// Linking the bonus credit by hand makes it the payslip's credit; the old one becomes extra-free.
	if err := f.svc.SetSalary(ctx, A, octSlip, SalaryLink, bonusTx.ID); err != nil {
		t.Fatal(err)
	}
	ms, _ = f.svc.SalaryForTransactions(ctx, A, []uuid.UUID{bonusTx.ID})
	if len(ms) != 1 || ms[0].PayslipID != octSlip || !ms[0].Manual || ms[0].Status != port.SalaryDiffers {
		t.Errorf("manual link = %+v", ms)
	}
	if err := f.svc.SetSalary(ctx, A, octSlip, SalaryLink, uuid.New()); err == nil {
		t.Error("linked an unknown transaction")
	}

	// Unsharing the September payslip takes its match and link private in the same transaction.
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", sepDoc, scope.Private)
	})
	if err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 0 {
		t.Errorf("spouse still sees %+v", ms)
	}
	if links := f.salaryLinks(t, A); links[sepTx.ID] != "private" {
		t.Errorf("links after unshare = %v", links)
	}
	// Deleting the document removes its links (the rows go with the payslip).
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		if err := (DocumentDerived{}).DeleteSubject(ctx, tx, "document", sepDoc); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM documents WHERE id = $1`, sepDoc)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if links := f.salaryLinks(t, A); len(links) != 1 {
		t.Errorf("links after delete = %v", links)
	}

	// The spouse has no payslips: her run does nothing.
	if run, err := f.svc.MatchSalaries(ctx, B); err != nil || run.Payslips != 0 {
		t.Errorf("spouse run = %+v %v", run, err)
	}
	if err := f.svc.RequestSalaryCheck(ctx, B); err != nil {
		t.Fatal(err)
	}
}

// A decision made by hand keeps following its credit: when the credit moves to a private account
// the match and its link turn private for the spouse, and re-sharing the payslip does not bring
// them back while the credit stays private.
func TestSalaryManualFollowsBooking(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sepTx := credit("2026-09-29", "3600.00", "Lohnbuero", "", "Zahlung")
	sepTx.Shared, sepTx.OwnerID = true, A.UserID
	filler := coverage("2026-08-01", "2026-11-19")
	bank := fakeBookings{byUser: map[uuid.UUID][]finport.Booking{
		A.UserID: append(slices.Clone(filler), sepTx),
		B.UserID: {sepTx},
	}}
	f.svc.WithBookings(bank)
	sepDoc := addDocument(t, f.db, A, scope.Household, "payslip", strings.Replace(datevPayslip, "Oktober 2026", "September 2026", 1))
	res, err := f.svc.ParseDocument(ctx, A, sepDoc)
	if err != nil {
		t.Fatal(err)
	}
	slipID := res.RecordID
	if err := f.svc.SetSalary(ctx, A, slipID, SalaryLink, sepTx.ID); err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 1 || ms[0].Visibility != scope.Household {
		t.Fatalf("spouse before = %+v", ms)
	}

	// A makes the account private: the spouse no longer sees the credit, and the finance event runs
	// A's matching.
	private := sepTx
	private.Shared = false
	bank.byUser[A.UserID] = append(slices.Clone(filler), private)
	bank.byUser[B.UserID] = nil
	if _, err := f.svc.MatchSalaries(ctx, A); err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 0 {
		t.Errorf("spouse still sees %+v", ms)
	}
	if links := f.salaryLinks(t, B); len(links) != 0 {
		t.Errorf("spouse links = %v", links)
	}
	ms, _ := f.svc.SalaryMatches(ctx, A, 2026)
	if len(ms) != 1 || !ms[0].Manual || ms[0].TransactionID != sepTx.ID || ms[0].Visibility != scope.Private {
		t.Errorf("owner after = %+v", ms)
	}
	// Unsharing and re-sharing the payslip document does not share the match again.
	for _, v := range []scope.Visibility{scope.Private, scope.Household} {
		err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", sepDoc, v)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 0 {
		t.Errorf("spouse after re-share = %+v", ms)
	}
	// The account is shared again: the run shares the match again.
	bank.byUser[A.UserID] = append(slices.Clone(filler), sepTx)
	bank.byUser[B.UserID] = []finport.Booking{sepTx}
	if _, err := f.svc.MatchSalaries(ctx, A); err != nil {
		t.Fatal(err)
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 1 || ms[0].Visibility != scope.Household {
		t.Errorf("spouse after re-share of the account = %+v", ms)
	}
	// The credit is deleted: the link lapses and the matcher decides again.
	bank.byUser[A.UserID] = slices.Clone(filler)
	bank.byUser[B.UserID] = nil
	if _, err := f.svc.MatchSalaries(ctx, A); err != nil {
		t.Fatal(err)
	}
	ms, _ = f.svc.SalaryMatches(ctx, A, 2026)
	if len(ms) != 1 || ms[0].Manual || ms[0].TransactionID != uuid.Nil || ms[0].Status != port.SalaryMissing {
		t.Errorf("after delete = %+v", ms)
	}
	if links := f.salaryLinks(t, A); len(links) != 0 {
		t.Errorf("links after delete = %v", links)
	}
	if ms, _ := f.svc.SalaryMatches(ctx, B, 2026); len(ms) != 0 {
		t.Errorf("spouse after delete = %+v", ms)
	}
}

// A spouse paid by the same employer to the shared account: once her payslip claims the credit, it
// is neither the owner's salary nor his bonus.
func TestSalarySpouseSameEmployer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	ownTx := credit("2026-10-30", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt 10/2026")
	ownTx.OwnerID = A.UserID
	herTx := credit("2026-10-30", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt 10/2026")
	herTx.Shared, herTx.OwnerID, herTx.AccountID = true, B.UserID, uuid.New()
	bank := fakeBookings{byUser: map[uuid.UUID][]finport.Booking{
		A.UserID: append(coverage("2026-08-01", "2026-11-19"), herTx, ownTx),
		B.UserID: append(coverage("2026-08-01", "2026-11-19"), herTx),
	}}
	f.svc.WithBookings(bank)
	for _, s := range []scope.Scope{B, A} {
		doc := addDocument(t, f.db, s, scope.Household, "payslip", datevPayslip)
		if _, err := f.svc.ParseDocument(ctx, s, doc); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.MatchSalaries(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	ms, _ := f.svc.SalaryMatches(ctx, A, 2026)
	for _, m := range ms {
		if m.PersonID == A.UserID && m.TransactionID == herTx.ID {
			t.Errorf("A claims the spouse's salary: %+v", m)
		}
		if m.PersonID == A.UserID && m.Status == port.SalaryMatched && m.TransactionID != ownTx.ID {
			t.Errorf("A matched = %+v", m)
		}
	}
}

// Sharing a payslip document queues its owner's matching run (which shares the matches whose credit
// is shared); other documents and other people's documents queue nothing.
func TestSalaryOnDocumentUpdated(t *testing.T) {
	f := newFixture(t)
	f.svc.WithBookings(fakeBookings{})
	h := EventHandler{svc: f.svc, db: f.db, ins: f.jobs, now: func() time.Time { return t0 }}
	doc := addDocument(t, f.db, f.hh.A, scope.Household, "payslip", datevPayslip)
	if _, err := f.svc.ParseDocument(context.Background(), f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	before := len(f.jobs.salaryJobs())
	inScope := scope.With(context.Background(), f.hh.A)
	for _, e := range []events.Event{
		{Kind: DocumentUpdatedKind, SubjectID: uuid.New(), OwnerID: f.hh.A.UserID},
		{Kind: DocumentUpdatedKind, SubjectID: doc, OwnerID: f.hh.B.UserID},
	} {
		if err := h.HandleEvent(inScope, e); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.jobs.salaryJobs()); n != before {
		t.Errorf("queued for another document: %d", n-before)
	}
	if err := h.HandleEvent(inScope, events.Event{Kind: DocumentUpdatedKind, SubjectID: doc, OwnerID: f.hh.A.UserID}); err != nil {
		t.Fatal(err)
	}
	if jobs := f.jobs.salaryJobs(); len(jobs) != before+1 || jobs[len(jobs)-1].UserID != f.hh.A.UserID {
		t.Errorf("salary jobs = %+v", jobs)
	}
}

func TestSalaryEventRouting(t *testing.T) {
	cases := []struct {
		e              eventInfo
		run, household bool
	}{
		{eventInfo{Kind: financeTxImported}, true, false},
		{eventInfo{Kind: financeTxImported, Household: true}, true, true},
		{eventInfo{Kind: financeAccountUpdated}, true, true},
		{eventInfo{Kind: financeTxCategorized, Payload: []byte(`{"source":"user"}`)}, false, false},
		{eventInfo{Kind: financeTxCategorized, Payload: []byte(`{"source":"pair"}`)}, true, false},
		{eventInfo{Kind: financeTxCategorized, Payload: []byte(`{"source":"story"}`), Household: true}, true, true},
		{eventInfo{Kind: "document.extracted"}, false, false},
	}
	for _, c := range cases {
		run, hh := salaryEvent(c.e)
		if run != c.run || hh != c.household {
			t.Errorf("%+v = %v %v", c.e, run, hh)
		}
	}
}

// repaidLinks are the caller's repays_payout links: transaction → visibility.
func (f *fixture) repaidLinks(t *testing.T, s scope.Scope) map[uuid.UUID]string {
	t.Helper()
	out := map[uuid.UUID]string{}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT to_id, visibility FROM evidence_links
			WHERE from_kind = 'payslip' AND to_kind = 'transaction' AND role = 'repays_payout'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var vis string
			if err := rows.Scan(&id, &vis); err != nil {
				return err
			}
			out[id] = vis
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func countKind(kinds []string, kind string) int {
	n := 0
	for _, k := range kinds {
		if k == kind {
			n++
		}
	}
	return n
}

// A payslip with a negative payout (the wage tax on an RSU vest above the cash pay) gets a
// repays_payout link to the debit that paid it back, and its match row is published when that link
// changes, so finance categorises the debit; a second run changes nothing, and the link follows the
// booking and the payslip's document. Invented employer and amounts.
func TestSalaryRepaidPayoutLinked(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	augTx := credit("2026-08-28", "3645.78", "Muster Software GmbH", employerIBAN, "Gehalt 08/2026")
	payback := credit("2026-09-28", "-18000.00", "Muster Software GmbH", employerIBAN, "RSU vesting September 2026 tax reimbursement")
	bank := fakeBookings{byUser: map[uuid.UUID][]finport.Booking{A.UserID: append(coverage("2026-07-01", "2026-12-19"), augTx, payback)}}
	f.svc.WithBookings(bank)
	augDoc := addDocument(t, f.db, A, scope.Private, "payslip", "August")
	sepDoc := addDocument(t, f.db, A, scope.Private, "payslip", "September")
	for doc, row := range map[uuid.UUID][2]string{augDoc: {"2026-08-01", "3645.78"}, sepDoc: {"2026-09-01", "-18000.00"}} {
		if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO payslips (owner_id, household_id, document_id, employer, period, gross, net, payout,
					parser) VALUES ($1, $2, $3, 'Muster Software GmbH', $4::date, 6000, 4000, $5::numeric, 'datev')`,
				A.UserID, A.HouseholdID, doc, row[0], row[1])
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := f.svc.MatchSalaries(ctx, A); err != nil {
		t.Fatal(err)
	}
	if links := f.repaidLinks(t, A); len(links) != 1 || links[payback.ID] != "private" {
		t.Fatalf("repaid links = %v", links)
	}
	if links := f.salaryLinks(t, A); len(links) != 1 || links[augTx.ID] == "" {
		t.Fatalf("the payback is no salary: %v", links)
	}
	ms, err := f.svc.SalaryMatches(ctx, A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := statuses(ms)["2026-09|no_payout"]; !ok || m.TransactionID != uuid.Nil {
		t.Fatalf("september = %+v", statuses(ms))
	}
	events := countKind(f.eventKinds(t, A), KindSalaryChecked)
	if run, err := f.svc.MatchSalaries(ctx, A); err != nil || run.Changed != 0 ||
		countKind(f.eventKinds(t, A), KindSalaryChecked) != events {
		t.Fatalf("second run = %+v %v", run, err)
	}

	// The debit is gone (deleted at the bank): the link goes, and the payslip's row is published.
	bank.byUser[A.UserID] = append(coverage("2026-07-01", "2026-12-19"), augTx)
	if run, err := f.svc.MatchSalaries(ctx, A); err != nil || run.Changed != 1 || len(f.repaidLinks(t, A)) != 0 {
		t.Fatalf("without the debit = %+v %v %v", run, err, f.repaidLinks(t, A))
	}
	bank.byUser[A.UserID] = append(bank.byUser[A.UserID], payback)
	if _, err := f.svc.MatchSalaries(ctx, A); err != nil || len(f.repaidLinks(t, A)) != 1 {
		t.Fatalf("back = %v %v", err, f.repaidLinks(t, A))
	}
	// The payslip's document goes: so does its link.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error { return deleteDerived(ctx, tx, sepDoc) }); err != nil {
		t.Fatal(err)
	}
	if links := f.repaidLinks(t, A); len(links) != 0 {
		t.Fatalf("after the document = %v", links)
	}
}
