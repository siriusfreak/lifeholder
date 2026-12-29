package forecast

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A newer payslip saying the money did not come (missing) or nothing is paid out ends the
// salary; so does a pay day well past without a fitting credit.
func TestSalaryStops(t *testing.T) {
	sep := booking("21000000-0000-0000-0000-000000000001", joint, "2026-09-30", "4200.00", "ACME GMBH LOHN", true)
	base := func() Inputs {
		return Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{sep},
			Salary: []payport.SalaryMatch{salaryMatch("2026-09-01", "2026-09-30", "4200.00", sep.ID, scope.Household)}}
	}
	// No October credit at all (its pay day 30.10. is three weeks back): stopped.
	if got := itemsOf(Compute(base()), KindSalary); len(got) != 0 {
		t.Fatalf("salary after a missed month: %v", dates(got))
	}
	for _, st := range []string{payport.SalaryMissing, payport.SalaryNoPayout} {
		in := base()
		// An October credit arrived (a different payment) but the payslip says the salary did not.
		in.Bookings = append(in.Bookings, booking("21000000-0000-0000-0000-000000000002", joint, "2026-10-30", "4200.00", "X", true))
		in.Salary = append(in.Salary, payport.SalaryMatch{PayslipID: uuid.New(), PersonID: owner, Employer: "ACME GmbH",
			Period: d("2026-10-01"), Status: st, Visibility: scope.Household})
		if got := itemsOf(Compute(in), KindSalary); len(got) != 0 {
			t.Fatalf("%s: salary still forecast %v", st, dates(got))
		}
	}
	// The October salary arrived but its payslip is not matched yet: the series goes on.
	in := base()
	in.Bookings = append(in.Bookings, booking("21000000-0000-0000-0000-000000000003", joint, "2026-10-29", "4210.00", "ACME", true))
	eq(t, "salary after an unmatched credit", dates(itemsOf(Compute(in), KindSalary)),
		[]string{"2026-11-30", "2026-12-31", "2027-01-29"})
}

// A credit the stories run netted against a purchase (a reimbursement, a person's money back) or
// money between people or own accounts is no salary: it does not stand in for the month's pay,
// however close its amount.
func TestStoryCreditIsNoSalary(t *testing.T) {
	sep := booking("24000000-0000-0000-0000-000000000001", joint, "2026-09-30", "4200.00", "ACME GMBH LOHN", true)
	for _, cat := range []string{"income.reimbursement", "transfers.people", "transfers.internal"} {
		oct := booking("24000000-0000-0000-0000-000000000002", joint, "2026-10-29", "4150.00", "Anna Muster", true)
		oct.CategoryKey = cat
		in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{sep, oct},
			Salary: []payport.SalaryMatch{salaryMatch("2026-09-01", "2026-09-30", "4200.00", sep.ID, scope.Household)}}
		if got := itemsOf(Compute(in), KindSalary); len(got) != 0 {
			t.Fatalf("%s credit taken for the October salary: %v", cat, dates(got))
		}
	}
	// The same credit as income.salary, not categorised yet or miscategorised (other.misc,
	// a spending category) is the October salary: the series goes on as after a salary.
	var want []string
	for _, cat := range []string{"income.salary", "", "other.misc", "shopping.electronics"} {
		oct := booking("24000000-0000-0000-0000-000000000003", joint, "2026-10-29", "4150.00", "ACME", true)
		oct.CategoryKey = cat
		in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{sep, oct},
			Salary: []payport.SalaryMatch{salaryMatch("2026-09-01", "2026-09-30", "4200.00", sep.ID, scope.Household)}}
		got := dates(itemsOf(Compute(in), KindSalary))
		if len(got) == 0 {
			t.Fatalf("a %q credit no longer continues the series", cat)
		}
		if want == nil {
			want = got
		}
		eq(t, "salary after a "+cat+" credit", got, want)
	}
}

// A salary a few days later than its learnt pay day shows today as overdue instead of vanishing.
func TestSalaryLateIsOverdue(t *testing.T) {
	oct := booking("22000000-0000-0000-0000-000000000001", joint, "2026-10-30", "4250.00", "ACME", true)
	in := Inputs{Viewer: owner, Today: d("2026-12-02"), Accounts: accounts(), Bookings: []finport.Booking{oct},
		Salary: []payport.SalaryMatch{salaryMatch("2026-10-01", "2026-10-30", "4250.00", oct.ID, scope.Household)}}
	got := itemsOf(Compute(in), KindSalary)
	eq(t, "late salary", dates(got), []string{"2026-12-02", "2026-12-31", "2027-01-29", "2027-02-26"})
	if !got[0].Overdue || got[1].Overdue {
		t.Fatalf("overdue flags %+v", got)
	}
	in.Today = d("2026-12-08") // more than a week late: stopped
	if got := itemsOf(Compute(in), KindSalary); len(got) != 0 {
		t.Fatalf("salary a week late still forecast %v", dates(got))
	}
}

// Private income on the shared account is out of the shared view and of the spouse's: those views
// must not warn about the shortfall its absence makes up.
func TestNoFalseShortfallOnSharedAccount(t *testing.T) {
	accs := accounts()
	accs[0].Balance = decp("251.77")
	oct := booking("23000000-0000-0000-0000-000000000001", joint, "2026-10-30", "4250.00", "ACME", true)
	rent := subport.PlannedSubscription{ID: uuid.New(), OwnerID: owner, Name: "Miete", Cadence: "monthly",
		Amount: dec("1200.00"), Currency: "EUR", AccountID: &joint, NextCharge: dp("2026-12-01"), Visibility: scope.Household}
	in := Inputs{Viewer: owner, Today: today, Accounts: accs, Bookings: []finport.Booking{oct},
		Salary:        []payport.SalaryMatch{salaryMatch("2026-10-01", "2026-10-30", "4250.00", oct.ID, scope.Private)},
		Subscriptions: []subport.PlannedSubscription{rent}}
	jointWarn := func(f Forecast) bool {
		for _, w := range f.Warnings {
			if w.AccountID == joint {
				return true
			}
		}
		return false
	}
	if jointWarn(Compute(in)) {
		t.Fatal("owner's view warns although the salary comes first")
	}
	in.Scope = ListHousehold
	if jointWarn(Compute(in)) {
		t.Fatal("household view warns about a shortfall private income covers")
	}
	// The spouse sees neither the payslip nor the private account.
	sp := Inputs{Viewer: spouse, Today: today, Accounts: []finport.AccountBalance{accs[0], accs[2]},
		Bookings: []finport.Booking{oct}, Subscriptions: []subport.PlannedSubscription{rent}}
	if jointWarn(Compute(sp)) {
		t.Fatal("spouse warned on the owner's account by default")
	}
	// A threshold the spouse set is an explicit request.
	sp.Thresholds = map[uuid.UUID]decimal.Decimal{joint: dec("0")}
	if !jointWarn(Compute(sp)) {
		t.Fatal("spouse's own threshold does not warn")
	}
	// Without the salary the owner is warned.
	in.Scope, in.Salary = ListAll, nil
	if !jointWarn(Compute(in)) {
		t.Fatal("owner not warned of a real shortfall")
	}
}

// A shared subscription paid from the owner's private account moves no balance in the spouse's
// view (it is not put on the joint account).
func TestHiddenAccountItemMovesNoBalance(t *testing.T) {
	accs := accounts()
	sp := Inputs{Viewer: spouse, Today: today, Accounts: []finport.AccountBalance{accs[0], accs[2]},
		Subscriptions: []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: owner, Name: "Strom", Cadence: "monthly",
			Amount: dec("5000.00"), Currency: "EUR", AccountID: &own, NextCharge: dp("2026-12-01"), Visibility: scope.Household}}}
	f := Compute(sp)
	items := itemsOf(f, KindSubscription)
	if len(items) != 3 || items[0].AccountID != nil {
		t.Fatalf("items %+v", items)
	}
	if len(f.Warnings) != 0 || !f.Out.IsZero() || !f.Total[len(f.Total)-1].Balance.Equal(f.Total[0].Balance) {
		t.Fatalf("hidden-account item moved balances: warnings %+v out %s", f.Warnings, f.Out)
	}
	for _, a := range f.Accounts {
		if !a.End.Equal(*a.Balance) {
			t.Fatalf("account %s moved: %s → %s", a.Name, a.Balance, a.End)
		}
	}
	// The owner's view books it on the private account.
	sp.Viewer, sp.Accounts = owner, accs
	for _, it := range itemsOf(Compute(sp), KindSubscription) {
		if it.AccountID == nil || *it.AccountID != own {
			t.Fatalf("owner's item %+v", it)
		}
	}
}

// A Finanzamt back-payment for an assessed year is no quarterly prepayment.
func TestBackPaymentIsNoPrepayment(t *testing.T) {
	fa := func(id, date, amount, purpose string) finport.Booking {
		b := booking(id, joint, date, amount, "Finanzamt Musterstadt", true)
		b.Purpose = purpose
		return b
	}
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{
		fa("24000000-0000-0000-0000-000000000001", "2026-03-10", "-800.00", "StNr 12/345/67890 ESt-VZ I/2026"),
		fa("24000000-0000-0000-0000-000000000002", "2026-06-10", "-800.00", "StNr 12/345/67890 ESt-VZ II/2026"),
		fa("24000000-0000-0000-0000-000000000003", "2026-09-10", "-800.00", "StNr 12/345/67890 ESt-VZ III/2026"),
		fa("24000000-0000-0000-0000-000000000004", "2026-10-20", "-4321.00", "Einkommensteuer 2024 Nachzahlung"),
	}}
	p := itemsOf(Compute(in), KindTaxPrepay)
	if len(p) != 1 || !p[0].Amount.Equal(dec("-800.00")) {
		t.Fatalf("prepayments %+v", p)
	}
	// Back-payments alone (one even on a quarter's due day, naming the earlier year) invent none.
	in.Bookings = []finport.Booking{
		fa("24000000-0000-0000-0000-000000000005", "2026-03-10", "-1500.00", "Einkommensteuer 2024"),
		fa("24000000-0000-0000-0000-000000000006", "2026-10-20", "-4321.00", "Einkommensteuer 2025 Nachzahlung"),
	}
	if p := itemsOf(Compute(in), KindTaxPrepay); len(p) != 0 {
		t.Fatalf("back-payments became prepayments %+v", p)
	}
}

// A subscription more than one cycle behind has stopped charging; a just-missed charge is overdue.
func TestStaleSubscriptions(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Subscriptions: []subport.PlannedSubscription{
		{ID: uuid.New(), OwnerID: owner, Name: "Old", Cadence: "monthly", Amount: dec("9.99"), Currency: "EUR",
			AccountID: &own, NextCharge: dp("2026-06-16"), Visibility: scope.Private},
		{ID: uuid.New(), OwnerID: owner, Name: "Late", Cadence: "monthly", Amount: dec("4.99"), Currency: "EUR",
			AccountID: &own, NextCharge: dp("2026-11-16"), Visibility: scope.Private},
	}}
	got := itemsOf(Compute(in), KindSubscription)
	eq(t, "charges", dates(got), []string{"2026-11-20", "2026-12-16", "2027-01-16", "2027-02-16"})
	for i, it := range got {
		if it.Label != "Late" || it.Overdue != (i == 0) {
			t.Fatalf("charge %d %+v", i, it)
		}
	}
}

// Without the purchase a series is taken for a plan of three: none after the third instalment.
// Instalments finance paired with the Klarna account still count, and they pay the Klarna debt
// down rather than lower the total.
func TestKlarnaPlanEnds(t *testing.T) {
	kb := func(id, date string) finport.Booking {
		return booking(id, joint, date, "-44.99", "Klarna Bank AB", true)
	}
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{
		kb("25000000-0000-0000-0000-000000000001", "2026-09-20"),
		kb("25000000-0000-0000-0000-000000000002", "2026-10-20"),
		kb("25000000-0000-0000-0000-000000000003", "2026-11-19"),
	}}
	if k := itemsOf(Compute(in), KindKlarna); len(k) != 0 {
		t.Fatalf("4th instalment of a finished plan %v", dates(k))
	}
	in.Bookings = in.Bookings[1:]
	in.Bookings[0].IsTransfer, in.Bookings[1].IsTransfer = true, true
	f := Compute(in)
	k := itemsOf(f, KindKlarna)
	if len(k) != 1 || !k[0].Estimated {
		t.Fatalf("klarna %+v", k)
	}
	if !f.Total[len(f.Total)-1].Balance.Equal(f.Total[0].Balance) {
		t.Fatalf("instalment counted as spending: %s → %s", f.Total[0].Balance, f.Total[len(f.Total)-1].Balance)
	}
	for _, a := range f.Accounts {
		if a.ID == klarna && !a.End.Equal(dec("44.99")) {
			t.Fatalf("klarna account end %s", a.End)
		}
	}
}

// Invoices without a due day get the matcher's 30 days; one collected by direct debit is left to
// the subscription that stands for it, and once due.
func TestInvoiceTermsAndDirectDebit(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(),
		Subscriptions: []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: owner, Name: "Stadtwerke Musterstadt",
			Cadence: "monthly", Amount: dec("80.00"), Currency: "EUR", AccountID: &joint, NextCharge: dp("2026-12-03"),
			Visibility: scope.Household}},
		Invoices: []finport.OpenInvoice{
			{ExtractionID: uuid.New(), Merchant: "Stadtwerke Musterstadt GmbH", Amount: dec("95.00"), Currency: "EUR",
				DueOn: dp("2026-12-10"), DirectDebit: true},
			{ExtractionID: uuid.New(), Merchant: "Vodafone", Amount: dec("40.00"), Currency: "EUR",
				DueOn: dp("2026-11-15"), DirectDebit: true},
			{ExtractionID: uuid.New(), Merchant: "Handwerker", Amount: dec("300.00"), Currency: "EUR", Date: dp("2026-10-31")},
		}}
	inv := itemsOf(Compute(in), KindInvoice)
	if len(inv) != 1 || inv[0].Label != "Handwerker" || inv[0].Overdue || !inv[0].Date.Equal(d("2026-11-30")) {
		t.Fatalf("invoices %+v", inv)
	}
}

// Audit 2026-11 (#2): an RSU vest month whose payslip pays nothing out (bonus, no_payout) or a
// bonus month paid with the bonus is no stopped salary: the series steps over it.
func TestSalaryStepsOverBonusMonth(t *testing.T) {
	sep := booking("25000000-0000-0000-0000-000000000001", joint, "2026-09-30", "4200.00", "ACME GMBH LOHN", true)
	vest := payport.SalaryMatch{PayslipID: uuid.New(), PersonID: owner, Employer: "ACME GmbH", Period: d("2026-10-01"),
		Status: payport.SalaryNoPayout, Bonus: true, Visibility: scope.Household}
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{sep},
		Salary: []payport.SalaryMatch{salaryMatch("2026-09-01", "2026-09-30", "4200.00", sep.ID, scope.Household), vest}}
	got := dates(itemsOf(Compute(in), KindSalary))
	if len(got) == 0 || got[0] != "2026-11-30" {
		t.Fatalf("salary after a vest month: %v", got)
	}
	// A bonus month paid with salary and bonus together (far off the usual amount) as well.
	bonus := booking("25000000-0000-0000-0000-000000000002", joint, "2026-10-30", "9900.00", "ACME GMBH LOHN", true)
	paid := salaryMatch("2026-10-01", "2026-10-30", "9900.00", bonus.ID, scope.Household)
	paid.Bonus = true
	in.Bookings, in.Salary = []finport.Booking{sep, bonus}, []payport.SalaryMatch{in.Salary[0], paid}
	if got := dates(itemsOf(Compute(in), KindSalary)); len(got) == 0 || got[0] != "2026-11-30" {
		t.Fatalf("salary after a bonus month: %v", got)
	}
	// A non-bonus month without payout still ends it (TestSalaryStops).
}
