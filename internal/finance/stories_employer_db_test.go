package finance

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// salaryLink links a payslip to the credit as payroll's matcher does (evidence_links role salary).
func (f *fixture) salaryLink(t *testing.T, s scope.Scope, txID uuid.UUID, vis scope.Visibility) {
	t.Helper()
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id,
			to_kind, to_id, role, confidence) VALUES ($1, $2, $3, 'payslip', $4, 'transaction', $5, 'salary', 1)`,
			s.UserID, s.HouseholdID, string(vis), uuid.New(), txID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) wantCategory(t *testing.T, s scope.Scope, id uuid.UUID, cat, src, what string) {
	t.Helper()
	if got, gotSrc, _ := f.state(t, s, id); got != cat || gotSrc != src {
		t.Fatalf("%s = %s/%s, want %s/%s", what, got, gotSrc, cat, src)
	}
}

// The employer's reimbursements stop counting as salary: an «Expenses …» credit, and a credit of
// the amount of one earlier card payment, become income.reimbursement (the latter netted against
// the payment); the payslips' credits, a person's category and payroll's own bookings stay.
func TestStoriesEmployerReimbursements(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.hh.A
	giro := f.kindAccount(t, owner, "Giro", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	const employer = "Example Tech Ltd"
	f.ingest(t, owner, giro,
		cardTx("2026-10-01", "-250.00", "Example Moebel"),
		p2p("2026-10-15", "250.00", employer, payrollIBAN, "Nachzahlung 09/2026"),
		cardTx("2026-10-20", "-2571.18", "EXAMPLE OPEN FOUNDATION"),
		p2p("2026-10-30", "3120.44", employer, payrollIBAN, "LOHN/GEHALT 10/2026"),
		p2p("2026-11-10", "2571.18", employer, payrollIBAN, ""),
		p2p("2026-11-15", "-412.00", employer, payrollIBAN, "RSU vesting 11/2026 tax reimbursement"),
		p2p("2026-11-20", "61.00", employer, payrollIBAN, "Expenses Oct 25"),
		p2p("2026-11-28", "83.40", employer, payrollIBAN, "Expenses Nov 25"))
	sofa := f.find(t, owner, giro.ID, "-250.00")
	second := f.find(t, owner, giro.ID, "250.00")
	conference := f.find(t, owner, giro.ID, "-2571.18")
	payout := f.find(t, owner, giro.ID, "3120.44")
	back := f.find(t, owner, giro.ID, "2571.18")
	rsu := f.find(t, owner, giro.ID, "-412.00")
	userSet := f.find(t, owner, giro.ID, "61.00")
	expenses := f.find(t, owner, giro.ID, "83.40")
	// As the pipeline left them: the purchases categorised, every employer booking salary.
	f.setTx(t, owner, sofa.ID, `category_key = 'shopping.home', category_source = 'llm'`)
	f.setTx(t, owner, conference.ID, `category_key = 'work.training', category_source = 'llm'`)
	for id, src := range map[uuid.UUID]string{second.ID: "rule", payout.ID: "rule", back.ID: "merchant", rsu.ID: "llm",
		expenses.ID: "knn"} {
		f.setTx(t, owner, id, `category_key = 'income.salary', category_source = $2, category_confidence = 0.8`, src)
	}
	f.setCategory(t, owner, userSet.ID, "income.salary")
	// Both payroll runs of October are explained by a payslip.
	f.salaryLink(t, owner, payout.ID, scope.Private)
	f.salaryLink(t, owner, second.ID, scope.Private)

	res := f.stories(t, owner)
	if res.Links != 1 || res.Categorized != 3 {
		t.Fatalf("first run = %+v", res)
	}
	f.wantCategory(t, owner, back.ID, catReimbursement, "story", "the card payment's reimbursement")
	f.wantCategory(t, owner, expenses.ID, catReimbursement, "story", "«Expenses Nov 25»")
	f.wantCategory(t, owner, payout.ID, "income.salary", "rule", "the payout")
	f.wantCategory(t, owner, second.ID, "income.salary", "rule", "the second payroll run")
	f.wantCategory(t, owner, rsu.ID, catEquityWageTax, "story", "the RSU tax sent back (no reimbursement, no salary)")
	f.wantCategory(t, owner, userSet.ID, "income.salary", "user", "the person's salary")
	if n := f.countRows(t, owner, `SELECT count(*) FROM evidence_links WHERE role = 'reimbursed_by' AND from_id = $1
		AND to_id = $2 AND NOT manual`, conference.ID, back.ID); n != 1 {
		t.Fatalf("reimbursement link = %d", n)
	}
	// History records the automatic change like the pipeline's.
	if ev := f.eventPayloads(t, owner, back.ID, KindTxCategorized); len(ev) != 1 || ev[0]["source"] != "story" ||
		ev[0]["category"] != catReimbursement {
		t.Fatalf("events = %v", ev)
	}
	if again := f.stories(t, owner); again != (StoryResult{}) {
		t.Fatalf("second run = %+v", again)
	}

	// The conference cost nothing; the income is the salary and what was not paid back for work.
	sum := f.periodSummary(t, owner, "2026-10-01", "2026-11-30")
	money(t, categorySum(sum, "work"), "0")
	ts, err := f.svc.TransactionStory(ctx, owner, back.ID)
	if err != nil || ts.Story == nil || ts.Story.Anchor != conference.ID {
		t.Fatalf("story = %+v %v", ts.Story, err)
	}
	money(t, ts.Story.Net, "0")

	// The payout later found to be no salary (the payslip link gone) is still no reimbursement: it
	// matches no purchase and says nothing of expenses.
	f.db.MustExec(t, owner, `DELETE FROM evidence_links WHERE role = 'salary' AND to_id = $1`, payout.ID)
	f.stories(t, owner)
	f.wantCategory(t, owner, payout.ID, "income.salary", "rule", "the payout without payslip")
}

// A shared credit is the employer's only by a signal the other member already sees: a private
// payslip link must not make their view of it change, but a household-visible payout visibly
// categorised as salary from the same IBAN says nothing of the payslip.
func TestStoriesEmployerSharedNeedsSharedSignal(t *testing.T) {
	f := newFixture(t)
	owner := f.hh.A
	priv := f.kindAccount(t, owner, "Giro", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	joint := f.kindAccount(t, owner, "Gemeinsam", "Example Bank", "DE02120300000000202051", KindChecking, scope.Household)
	f.ingest(t, owner, priv, p2p("2026-10-30", "3120.44", "Example Tech Ltd", payrollIBAN, "LOHN/GEHALT 10/2026"))
	f.ingest(t, owner, joint, p2p("2026-11-28", "83.40", "Example Tech Ltd", payrollIBAN, "Expenses Nov 25"),
		p2p("2026-11-30", "3120.44", "Example Tech Ltd", payrollIBAN, "LOHN/GEHALT 11/2026"))
	payout := f.find(t, owner, priv.ID, "3120.44")
	expenses := f.find(t, owner, joint.ID, "83.40")
	shared := f.find(t, owner, joint.ID, "3120.44")
	f.setTx(t, owner, payout.ID, `category_key = 'income.salary', category_source = 'rule'`)
	f.setTx(t, owner, expenses.ID, `category_key = 'income.salary', category_source = 'llm'`)
	f.setTx(t, owner, shared.ID, `category_key = NULL, category_source = NULL`)
	f.salaryLink(t, owner, payout.ID, scope.Private)
	f.salaryLink(t, owner, shared.ID, scope.Private)
	f.stories(t, owner)
	f.wantCategory(t, owner, expenses.ID, "income.salary", "llm", "shared credit by a private signal")

	// The shared payout (its payslip still private) visibly categorised as salary is a shared signal,
	// as on a joint account the payroll pays into.
	f.setTx(t, owner, shared.ID, `category_key = 'income.salary', category_source = 'rule'`)
	if res := f.stories(t, owner); res.Categorized != 1 {
		t.Fatalf("run = %+v", res)
	}
	f.wantCategory(t, owner, expenses.ID, catReimbursement, "story", "shared credit by a shared salary payout")
	f.wantCategory(t, owner, shared.ID, "income.salary", "rule", "the shared payout")
	if again := f.stories(t, owner); again != (StoryResult{}) {
		t.Fatalf("second run = %+v", again)
	}
}

// Without payslips, an IBAN is the employer's only by a salary credit the run itself never
// recategorises (worded as pay, or set by hand): credits that are all expenses, labelled salary by
// the pipeline, stay as they are run after run instead of flipping back and forth.
func TestStoriesEmployerFallbackIsStable(t *testing.T) {
	f := newFixture(t)
	owner := f.hh.A
	giro := f.kindAccount(t, owner, "Giro", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	const company = "DE89370400440532013000"
	f.ingest(t, owner, giro,
		cardTx("2026-10-01", "-61.00", "EXAMPLE HOTEL"),
		p2p("2026-10-20", "61.00", "Example Tech Ltd", company, "Expenses Oct 25"),
		p2p("2026-11-20", "83.40", "Example Tech Ltd", company, "Expenses Nov 25"))
	hotel := f.find(t, owner, giro.ID, "-61.00")
	oct := f.find(t, owner, giro.ID, "61.00")
	nov := f.find(t, owner, giro.ID, "83.40")
	f.setTx(t, owner, hotel.ID, `category_key = 'travel.accommodation', category_source = 'llm'`)
	for _, id := range []uuid.UUID{oct.ID, nov.ID} {
		f.setTx(t, owner, id, `category_key = 'income.salary', category_source = 'llm', category_confidence = 0.8`)
	}
	for run := range 2 {
		if res := f.stories(t, owner); res.Categorized != 0 {
			t.Fatalf("run %d = %+v", run+1, res)
		}
		f.wantCategory(t, owner, oct.ID, "income.salary", "llm", "October's expenses")
		f.wantCategory(t, owner, nov.ID, "income.salary", "llm", "November's expenses")
	}

	// A salary payout from that IBAN worded as pay marks the employer, and stays one.
	f.ingest(t, owner, giro, p2p("2026-11-28", "3120.44", "Example Tech Ltd", company, "Salary 11/2026"))
	payout := f.find(t, owner, giro.ID, "3120.44")
	f.setTx(t, owner, payout.ID, `category_key = 'income.salary', category_source = 'llm'`)
	if res := f.stories(t, owner); res.Categorized != 2 {
		t.Fatalf("with a payout = %+v", res)
	}
	f.wantCategory(t, owner, oct.ID, catReimbursement, "story", "October's expenses")
	f.wantCategory(t, owner, nov.ID, catReimbursement, "story", "November's expenses")
	f.wantCategory(t, owner, payout.ID, "income.salary", "llm", "the payout")
	for run := range 2 {
		if again := f.stories(t, owner); again != (StoryResult{}) {
			t.Fatalf("run %d after = %+v", run+2, again)
		}
	}
}

// repaidLink links a payslip to the debit that pays its negative payout back, as payroll's matcher
// does (evidence_links role repays_payout).
func (f *fixture) repaidLink(t *testing.T, s scope.Scope, txID uuid.UUID, vis scope.Visibility) {
	t.Helper()
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id,
			to_kind, to_id, role, confidence) VALUES ($1, $2, $3, 'payslip', $4, 'transaction', $5, 'repays_payout', 1)`,
			s.UserID, s.HouseholdID, string(vis), uuid.New(), txID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// The debit that pays the employer back a payslip's negative payout (the wage tax on an RSU vest
// above the cash pay) becomes taxes.equity_wage_tax by payroll's link, or by its own wording when it
// goes to the employer's IBAN; a person's category stays; a shared debit needs a shared link or a
// shared employer signal (a private payslip shapes nothing the spouse sees); once the link goes the
// categoriser decides again. Before that, as income.salary, it lowers the income in the Money page's
// totals instead of counting as spending. Invented employer and amounts.
func TestStoriesRepaidPayout(t *testing.T) {
	f := newFixture(t)
	owner := f.hh.A
	giro := f.kindAccount(t, owner, "Giro", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	joint := f.kindAccount(t, owner, "Gemeinsam", "Example Bank", "DE02120300000000202051", KindChecking, scope.Household)
	const employer = "Example Tech Ltd"
	f.ingest(t, owner, giro,
		p2p("2026-09-30", "3120.44", employer, payrollIBAN, "LOHN/GEHALT 09/2026"),
		p2p("2026-10-28", "-18000.00", employer, payrollIBAN, "Ueberweisung 10/2026"),
		p2p("2026-11-27", "-900.00", employer, payrollIBAN, "RSU vesting November 2026 tax reimbursement"),
		p2p("2026-12-01", "-300.00", employer, payrollIBAN, "RSU vesting tax reimbursement"),
		p2p("2026-12-02", "-450.00", employer, payrollIBAN, "Example Aktiengesellschaft Rueckzahlung Gehaltsvorschuss"),
		cardTx("2026-10-05", "-50.00", "Example Market"))
	f.ingest(t, owner, joint, p2p("2026-12-28", "-700.00", employer, payrollIBAN, "RSU vesting December 2026 tax"))
	salary := f.find(t, owner, giro.ID, "3120.44")
	oct := f.find(t, owner, giro.ID, "-18000.00")
	nov := f.find(t, owner, giro.ID, "-900.00")
	worded := f.find(t, owner, giro.ID, "-300.00")
	dec := f.find(t, owner, joint.ID, "-700.00")
	market := f.find(t, owner, giro.ID, "-50.00")
	advance := f.find(t, owner, giro.ID, "-450.00")
	f.setTx(t, owner, salary.ID, `category_key = 'income.salary', category_source = 'rule'`)
	for _, id := range []uuid.UUID{oct.ID, worded.ID, dec.ID} {
		f.setTx(t, owner, id, `category_key = 'income.salary', category_source = 'merchant', category_confidence = 0.8`)
	}
	f.setTx(t, owner, market.ID, `category_key = 'groceries', category_source = 'llm'`)
	f.setCategory(t, owner, nov.ID, "income.salary")
	f.salaryLink(t, owner, salary.ID, scope.Private)

	// The guard: a debit under an income category takes back income; it is no expense.
	sum := f.periodSummary(t, owner, "2026-09-01", "2026-12-31")
	money(t, sum.Income, "-16779.56")
	money(t, sum.Expenses, "-500")
	money(t, categorySum(sum, "income"), "0")

	f.repaidLink(t, owner, oct.ID, scope.Private)
	f.repaidLink(t, owner, nov.ID, scope.Private)
	f.repaidLink(t, owner, dec.ID, scope.Private) // a private link on a shared debit
	if res := f.stories(t, owner); res.Categorized != 2 {
		t.Fatalf("first run = %+v", res)
	}
	f.wantCategory(t, owner, oct.ID, catEquityWageTax, "story", "the October payback (linked)")
	f.wantCategory(t, owner, worded.ID, catEquityWageTax, "story", "a worded payback to the employer")
	f.wantCategory(t, owner, nov.ID, "income.salary", "user", "the person's category")
	f.wantCategory(t, owner, dec.ID, "income.salary", "merchant", "the shared debit by private signals only")
	f.wantCategory(t, owner, salary.ID, "income.salary", "rule", "the salary")
	if got, _, _ := f.state(t, owner, advance.ID); got == catEquityWageTax {
		t.Fatalf("a salary advance paid back to the employer became %s", got)
	}
	if ev := f.eventPayloads(t, owner, oct.ID, KindTxCategorized); len(ev) != 1 || ev[0]["source"] != "story" ||
		ev[0]["category"] != catEquityWageTax {
		t.Fatalf("events = %v", ev)
	}
	if again := f.stories(t, owner); again != (StoryResult{}) {
		t.Fatalf("second run = %+v", again)
	}
	sum = f.periodSummary(t, owner, "2026-09-01", "2026-12-31")
	money(t, categorySum(sum, "taxes"), "-18300")

	// A shared salary credit from the same IBAN, visibly salary, makes the employer a shared signal: the
	// shared worded debit is the payback (its private link is not needed and says nothing).
	f.ingest(t, owner, joint, p2p("2026-10-30", "3120.44", employer, payrollIBAN, "LOHN/GEHALT 10/2026"))
	shared := f.find(t, owner, joint.ID, "3120.44")
	f.setTx(t, owner, shared.ID, `category_key = 'income.salary', category_source = 'rule'`)
	f.salaryLink(t, owner, shared.ID, scope.Private)
	f.stories(t, owner)
	f.wantCategory(t, owner, dec.ID, catEquityWageTax, "story", "the shared worded debit to the shared employer")

	// Payroll took the unworded debit's link back: the categoriser decides again.
	f.db.MustExec(t, owner, `DELETE FROM evidence_links WHERE role = 'repays_payout' AND to_id = $1`, oct.ID)
	f.stories(t, owner)
	f.wantCategory(t, owner, oct.ID, "", "", "the debit without the link")
}

// Payroll's salary matching changing (a payback link among it) runs the payslip owner's stories,
// and nobody else's; other events do not.
func TestStoryHandler(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := &StoryHandler{db: f.db, ins: f.jobs}
	A := f.hh.A
	ev := func(kind string, vis scope.Visibility) events.Event {
		return events.Event{Kind: kind, OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: vis, SubjectID: uuid.New()}
	}
	for _, e := range []events.Event{ev(payrollSalaryChecked, scope.Household), ev(KindTxImported, scope.Private)} {
		if err := h.HandleEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	if got := jobsOf[StoryArgs](f.jobs); len(got) != 1 || got[0].Scope() != A {
		t.Fatalf("stories jobs = %+v", got)
	}
}
