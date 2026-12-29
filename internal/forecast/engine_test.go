package forecast

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var (
	today  = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	owner  = uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	spouse = uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	joint  = uuid.MustParse("10000000-0000-0000-0000-000000000001") // owner's shared checking account
	own    = uuid.MustParse("10000000-0000-0000-0000-000000000002") // owner's private checking account
	klarna = uuid.MustParse("10000000-0000-0000-0000-000000000003") // shared BNPL account
	theirs = uuid.MustParse("10000000-0000-0000-0000-000000000004") // spouse's private account
)

func d(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *time.Time { t := d(s); return &t }

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal { v := dec(s); return &v }

func accounts() []finport.AccountBalance {
	return []finport.AccountBalance{
		{ID: joint, OwnerID: owner, Name: "Gemeinschaftskonto", Kind: kindChecking, Currency: "EUR", Shared: true,
			Balance: decp("3000.00"), BalanceAt: dp("2026-11-20")},
		{ID: own, OwnerID: owner, Name: "Mein Konto", Kind: kindChecking, Currency: "EUR", Balance: decp("100.00"),
			BalanceAt: dp("2026-11-20")},
		{ID: klarna, OwnerID: owner, Name: "Klarna", Kind: kindBNPL, Currency: "EUR", Shared: true, Balance: decp("0")},
	}
}

func booking(id string, acc uuid.UUID, date, amount, name string, shared bool) finport.Booking {
	return finport.Booking{ID: uuid.MustParse(id), OwnerID: owner, AccountID: acc, BookingDate: d(date), Amount: dec(amount),
		Currency: "EUR", Name: name, Shared: shared}
}

func salaryMatch(period, booked, amount string, tx uuid.UUID, vis scope.Visibility) payport.SalaryMatch {
	return payport.SalaryMatch{PayslipID: uuid.New(), PersonID: owner, Employer: "ACME GmbH", Period: d(period),
		Status: payport.SalaryMatched, TransactionID: tx, BookingDate: dp(booked), Received: decp(amount), Visibility: vis}
}

func itemsOf(f Forecast, kind string) []Item {
	var out []Item
	for _, it := range f.Items {
		if it.Kind == kind {
			out = append(out, it)
		}
	}
	return out
}

func dates(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Date.Format(time.DateOnly)
	}
	return out
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", what, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", what, got, want)
		}
	}
}

func TestSalaryContinuesOnLearntPayDay(t *testing.T) {
	sep := booking("20000000-0000-0000-0000-000000000001", joint, "2026-09-30", "4200.00", "ACME GMBH LOHN", true)
	oct := booking("20000000-0000-0000-0000-000000000002", joint, "2026-10-30", "4250.00", "ACME GMBH LOHN", true)
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{sep, oct},
		Salary: []payport.SalaryMatch{
			salaryMatch("2026-09-01", "2026-09-30", "4200.00", sep.ID, scope.Household),
			salaryMatch("2026-10-01", "2026-10-30", "4250.00", oct.ID, scope.Household),
		}}
	f := Compute(in)
	got := itemsOf(f, KindSalary)
	// 30.9. (Wednesday) and 30.10. (Friday; the 31st is a Saturday) are both the month's last working
	// day; 31.1.2027 is a Sunday, so the salary comes on Friday 29.1.
	eq(t, "salary days", dates(got), []string{"2026-11-30", "2026-12-31", "2027-01-29"})
	for _, it := range got {
		if !it.Amount.Equal(dec("4250.00")) || it.AccountID == nil || *it.AccountID != joint || !it.Shared {
			t.Fatalf("salary item %+v", it)
		}
	}
	if !f.In.Equal(dec("12750.00")) {
		t.Fatalf("in = %s", f.In)
	}
}

func TestPrivateItemsStayOutOfTheHouseholdView(t *testing.T) {
	oct := booking("20000000-0000-0000-0000-000000000002", joint, "2026-10-30", "4250.00", "ACME", true)
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{oct},
		// The payslip is private: the salary link is private although the credit is on the shared account.
		Salary: []payport.SalaryMatch{salaryMatch("2026-10-01", "2026-10-30", "4250.00", oct.ID, scope.Private)},
		Invoices: []finport.OpenInvoice{{ExtractionID: uuid.New(), Merchant: "Stadtwerke", Amount: dec("80.00"),
			Currency: "EUR", DueOn: dp("2026-11-28")}},
		Subscriptions: []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: owner, Name: "Miete", Cadence: "monthly",
			Amount: dec("1500.00"), Currency: "EUR", AccountID: &joint, NextCharge: dp("2026-12-01"), Visibility: scope.Household}},
	}
	all := Compute(in)
	if len(itemsOf(all, KindSalary)) == 0 || len(itemsOf(all, KindInvoice)) != 1 {
		t.Fatalf("owner's view misses private items: %+v", all.Items)
	}
	in.Scope = ListHousehold
	hh := Compute(in)
	for _, it := range hh.Items {
		if !it.Shared {
			t.Fatalf("household view has a private item %+v", it)
		}
	}
	if len(itemsOf(hh, KindSubscription)) != 3 || len(hh.Accounts) != 2 {
		t.Fatalf("household view: items %+v accounts %d", hh.Items, len(hh.Accounts))
	}
	for _, a := range hh.Accounts {
		if a.ID == own {
			t.Fatal("household view shows the private account")
		}
	}
	in.Scope = ListMine
	in.Accounts = append(in.Accounts, finport.AccountBalance{ID: theirs, OwnerID: spouse, Kind: kindChecking, Shared: true,
		Balance: decp("10")})
	for _, a := range Compute(in).Accounts {
		if a.OwnerID != owner {
			t.Fatal("mine shows the spouse's account")
		}
	}
}

func TestSubscriptionsInvoicesAndWarnings(t *testing.T) {
	rentID := uuid.New()
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(),
		Subscriptions: []subport.PlannedSubscription{
			{ID: rentID, OwnerID: owner, Name: "Miete", Cadence: "monthly", Amount: dec("2077.77"), Currency: "EUR",
				AccountID: &own, NextCharge: dp("2026-12-01"), Visibility: scope.Private},
			// Expected yesterday, not booked yet: shown today.
			{ID: uuid.New(), OwnerID: owner, Name: "Netflix", Cadence: "monthly", Amount: dec("13.99"), Currency: "EUR",
				AccountID: &own, NextCharge: dp("2026-11-19"), Visibility: scope.Private},
			// Cancelled with the term ending in December: one more charge.
			{ID: uuid.New(), OwnerID: owner, Name: "Gym", Cadence: "monthly", Amount: dec("30.00"), Currency: "EUR",
				AccountID: &own, NextCharge: dp("2026-11-25"), TermEnd: dp("2026-12-24"), Visibility: scope.Private},
		},
		Invoices: []finport.OpenInvoice{{ExtractionID: uuid.New(), Merchant: "Zahnarzt", Amount: dec("120.00"),
			Currency: "EUR", DueOn: dp("2026-11-10")}},
	}
	f := Compute(in)
	var rent []Item
	for _, it := range itemsOf(f, KindSubscription) {
		if it.SourceID == rentID {
			rent = append(rent, it)
		}
	}
	eq(t, "rent", dates(rent), []string{"2026-12-01", "2027-01-01", "2027-02-01"})
	inv := itemsOf(f, KindInvoice)
	if len(inv) != 1 || !inv[0].Overdue || !inv[0].Date.Equal(today) || inv[0].AccountID == nil || inv[0].Shared {
		t.Fatalf("invoice %+v", inv)
	}
	var gym int
	for _, it := range itemsOf(f, KindSubscription) {
		if it.Label == "Gym" {
			gym++
		}
	}
	if gym != 1 {
		t.Fatalf("gym charges = %d, want 1 (25.11.; 25.12. is after the term)", gym)
	}
	if len(f.Warnings) == 0 || f.Warnings[0].AccountID == joint {
		t.Fatalf("warnings %+v", f.Warnings)
	}
	w := f.Warnings[0]
	// The invoice has no account: it goes to the owner's main checking account (no debits yet on
	// either: the first by id, the joint one). The private account falls short with the rent.
	if *inv[0].AccountID != joint || w.AccountID != own || !w.Date.Equal(d("2026-12-01")) || !w.Balance.Equal(dec("-2021.76")) {
		t.Fatalf("warning %+v, invoice on %v", w, *inv[0].AccountID)
	}
	for _, a := range f.Accounts {
		if a.ID == klarna && a.Threshold != nil {
			t.Fatal("a BNPL account warns without a threshold")
		}
	}
	// The owner's own threshold on the shared account.
	in.Thresholds = map[uuid.UUID]decimal.Decimal{joint: dec("5000")}
	f = Compute(in)
	found := false
	for _, w := range f.Warnings {
		found = found || w.AccountID == joint
	}
	if !found {
		t.Fatal("no warning under the threshold")
	}
}

func TestKlarnaInstalmentsAndDedupe(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Bookings: []finport.Booking{
		booking("30000000-0000-0000-0000-000000000001", klarna, "2026-10-01", "-300.00", "MediaMarkt", true),
		booking("30000000-0000-0000-0000-000000000002", joint, "2026-10-15", "-100.00", "Klarna Bank AB", true),
		booking("30000000-0000-0000-0000-000000000003", joint, "2026-11-14", "-100.00", "Klarna Bank AB", true),
	}}
	f := Compute(in)
	k := itemsOf(f, KindKlarna)
	eq(t, "klarna", dates(k), []string{"2026-12-14"})
	if k[0].Estimated || k[0].Label != "Klarna · MediaMarkt" || !k[0].Amount.Equal(dec("-100.00")) {
		t.Fatalf("klarna item %+v", k[0])
	}
	// The same payment as a detected subscription wins.
	in.Subscriptions = []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: owner, Name: "Klarna", Cadence: "monthly",
		Amount: dec("100.00"), Currency: "EUR", AccountID: &joint, NextCharge: dp("2026-12-14"), Visibility: scope.Household}}
	f = Compute(in)
	if n := len(itemsOf(f, KindKlarna)); n != 0 {
		t.Fatalf("klarna repeated a subscription (%d)", n)
	}
}

func TestPrepayments(t *testing.T) {
	doc := uuid.New()
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(),
		Prepayments: []PrepaymentNotice{{DocumentID: doc, OwnerID: owner, Visibility: scope.Household, Years: []int{2026, 2027}}}}
	f := Compute(in)
	p := itemsOf(f, KindTaxPrepay)
	eq(t, "prepayments", dates(p), []string{"2026-12-10"})
	if !p[0].AmountUnknown || !p[0].Amount.IsZero() {
		t.Fatalf("prepayment without a payment %+v", p[0])
	}
	in.Bookings = []finport.Booking{booking("40000000-0000-0000-0000-000000000001", joint, "2026-09-10", "-1200.00",
		"Finanzamt Musterstadt", true)}
	p = itemsOf(Compute(in), KindTaxPrepay)
	if len(p) != 1 || !p[0].Amount.Equal(dec("-1200.00")) || p[0].AmountUnknown || *p[0].AccountID != joint || !p[0].Shared {
		t.Fatalf("prepayment %+v", p)
	}
	// A refund from the Finanzamt is no prepayment.
	in.Prepayments = nil
	in.Bookings = []finport.Booking{booking("40000000-0000-0000-0000-000000000002", joint, "2025-12-04", "1810.00",
		"Finanzamt Musterstadt", true)}
	if n := len(itemsOf(Compute(in), KindTaxPrepay)); n != 0 {
		t.Fatalf("refund became %d prepayments", n)
	}
}

func TestYearlyPlan(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(), Subscriptions: []subport.PlannedSubscription{
		{ID: uuid.New(), OwnerID: owner, Name: "Haftpflicht", Category: "insurance", Cadence: "yearly", Amount: dec("120.00"),
			Currency: "EUR", AccountID: &joint, NextCharge: dp("2027-03-01"), Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: owner, Name: "Kfz", Category: "insurance", Cadence: "halfyearly", Amount: dec("300.00"),
			Currency: "EUR", AccountID: &own, NextCharge: dp("2026-12-15"), Visibility: scope.Private},
		{ID: uuid.New(), OwnerID: owner, Name: "Netflix", Cadence: "monthly", Amount: dec("13.99"), Currency: "EUR",
			Visibility: scope.Private},
	}}
	y := Compute(in).Yearly
	if len(y.Items) != 2 || !y.Monthly.Equal(dec("60.00")) {
		t.Fatalf("yearly %+v", y)
	}
	for _, p := range y.Items {
		switch p.Name {
		case "Haftpflicht":
			if p.MonthsLeft != 4 || !p.Needed.Equal(dec("30.00")) || !p.Monthly.Equal(dec("10.00")) {
				t.Fatalf("Haftpflicht %+v", p)
			}
		case "Kfz":
			if !p.PerYear.Equal(dec("600.00")) || p.MonthsLeft != 1 || !p.Needed.Equal(dec("300.00")) {
				t.Fatalf("Kfz %+v", p)
			}
		}
	}
	in.Scope = ListHousehold
	if y := Compute(in).Yearly; len(y.Items) != 1 || y.Items[0].Name != "Haftpflicht" {
		t.Fatalf("household yearly %+v", y.Items)
	}
}

func TestNetWorth(t *testing.T) {
	acc := accounts()[:2]
	bk := []finport.Booking{
		booking("50000000-0000-0000-0000-000000000001", joint, "2026-10-10", "500.00", "x", true),
		booking("50000000-0000-0000-0000-000000000002", joint, "2026-11-05", "-100.00", "y", true),
		{ID: uuid.New(), AccountID: joint, BookingDate: d("2026-11-06"), Amount: dec("-999"), CategoryKey: duplicateCategory},
	}
	days := MonthDays(d("2026-09-01"), today)
	eq(t, "days", func() []string {
		var s []string
		for _, x := range days {
			s = append(s, x.Format(time.DateOnly))
		}
		return s
	}(), []string{"2026-09-30", "2026-10-31", "2026-11-20"})
	broker := uuid.New()
	nw := ComputeNetWorth(NetWorthInputs{Viewer: owner, Scope: ListAll, Days: days, Accounts: acc, Bookings: bk,
		Valuations: []investport.Valuation{{AccountID: broker, OwnerID: owner, Visibility: scope.Private, Day: d("2026-11-20"),
			Securities: dec("1000"), Cash: dec("50")}}})
	want := []string{"2700.00", "3200.00", "4150.00"}
	for i, p := range nw.Points {
		if p.Total.StringFixed(2) != want[i] {
			t.Fatalf("point %d = %s (bank %s broker %s), want %s", i, p.Total, p.Bank, p.Broker, want[i])
		}
	}
	if nw.BankAccounts != 2 || nw.BrokerAccounts != 1 || nw.Excluded != 0 {
		t.Fatalf("counts %+v", nw)
	}
	// An account without a reported balance is counted as left out, not summed as 0.
	noBalance := acc[0]
	noBalance.ID, noBalance.Balance = uuid.New(), nil
	if x := ComputeNetWorth(NetWorthInputs{Viewer: owner, Scope: ListAll, Days: days, Accounts: append(slices.Clone(acc), noBalance)}); x.Excluded != 1 ||
		x.BankAccounts != 2 {
		t.Fatalf("an account without a balance: %+v", x)
	}
	hh := ComputeNetWorth(NetWorthInputs{Viewer: owner, Scope: ListHousehold, Days: days, Accounts: acc, Bookings: bk,
		Valuations: []investport.Valuation{{AccountID: broker, OwnerID: owner, Visibility: scope.Private, Day: d("2026-11-20"),
			Securities: dec("1000")}}})
	if last := hh.Points[2]; !last.Total.Equal(dec("3000")) || hh.BrokerAccounts != 0 {
		t.Fatalf("household net worth %+v", hh)
	}
}

// A bill mailed and its scan on Drive are one outflow; a document that says direct debit pays
// itself once due; a document invoice links to the document.
func TestInvoiceDocumentCopies(t *testing.T) {
	mailID, scanID, debitID := uuid.New(), uuid.New(), uuid.New()
	invs := []finport.OpenInvoice{
		{ExtractionID: mailID, Merchant: "Stadtwerke Musterstadt", Amount: dec("80.00"), Currency: "EUR", Date: dp("2026-11-15")},
		{ExtractionID: scanID, Merchant: "Stadtwerke Musterstadt GmbH", Amount: dec("80.00"), Currency: "EUR", Date: dp("2026-11-16"),
			DueOn: dp("2026-12-01"), Document: true},
		{ExtractionID: debitID, Merchant: "Allianz", Amount: dec("40.00"), Currency: "EUR", DueOn: dp("2026-11-10"),
			DirectDebit: true, Document: true},
		{ExtractionID: uuid.New(), Merchant: "Zahnarzt", Amount: dec("120.00"), Currency: "EUR", DueOn: dp("2026-12-05"), Document: true},
	}
	items := invoiceItems(invs, nil, owner, today, today.AddDate(0, 3, 0))
	if len(items) != 2 {
		t.Fatalf("items %+v", items)
	}
	if items[0].SourceID != mailID || items[0].SourceKind != "mail_extraction" || !items[0].Date.Equal(d("2026-12-01")) {
		t.Fatalf("mail invoice %+v", items[0])
	}
	if items[1].Label != "Zahnarzt" || items[1].SourceKind != "document" {
		t.Fatalf("document invoice %+v", items[1])
	}
}

// A stale or drifting bank feed (finance/port.FeedHealth, §9.24): the account's balance is not
// projected from — no points, no warning, nothing in the total — while the others still are.
func TestUnreliableFeedNotProjected(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(),
		Subscriptions: []subport.PlannedSubscription{
			{ID: uuid.New(), OwnerID: owner, Name: "Miete", Cadence: "monthly", Amount: dec("2077.77"), Currency: "EUR",
				AccountID: &own, NextCharge: dp("2026-12-01"), Visibility: scope.Private}},
	}
	base := Compute(in)
	if len(base.Warnings) == 0 {
		t.Fatal("no warning without feed health")
	}
	in.Unreliable = map[uuid.UUID]string{own: finport.HealthStale}
	f := Compute(in)
	for _, w := range f.Warnings {
		if w.AccountID == own {
			t.Fatalf("a stale account warns: %+v", w)
		}
	}
	var seen bool
	for _, a := range f.Accounts {
		if a.ID != own {
			if a.Balance != nil && len(a.Points) == 0 {
				t.Fatalf("a healthy account lost its projection: %+v", a)
			}
			continue
		}
		seen = true
		if a.FeedHealth != finport.HealthStale || len(a.Points) != 0 {
			t.Fatalf("stale account %+v", a)
		}
	}
	if !seen {
		t.Fatal("the stale account left the list")
	}
	ownStart := balanceOn(accountByID(in.Accounts, own), in.Bookings, today)
	if got, want := f.Total[0].Balance, base.Total[0].Balance.Sub(ownStart); !got.Equal(want) {
		t.Fatalf("total %s, want %s without the stale account", got, want)
	}
}

func accountByID(as []finport.AccountBalance, id uuid.UUID) finport.AccountBalance {
	for _, a := range as {
		if a.ID == id {
			return a
		}
	}
	return finport.AccountBalance{}
}

// «Сейчас» is the money on the accounts, not the end of today: a charge expected today (a mail
// receipt not booked yet) and an overdue one move the line from today on, and are reported apart.
func TestComputeNowBeforeDueItems(t *testing.T) {
	accs := accounts()
	accs[2].Balance = decp("-200.00") // a drifting Klarna feed stays out of «now» as out of the total
	f := Compute(Inputs{Viewer: owner, Today: today, Accounts: accs,
		Unreliable: map[uuid.UUID]string{klarna: finport.HealthDrift},
		Invoices: []finport.OpenInvoice{
			{ExtractionID: uuid.New(), Merchant: "Muster GmbH", Amount: dec("117.00"), Currency: "EUR", DueOn: dp("2026-11-20")},
			{ExtractionID: uuid.New(), Merchant: "Beispiel AG", Amount: dec("30.00"), Currency: "EUR", DueOn: dp("2026-11-05")},
			{ExtractionID: uuid.New(), Merchant: "Später KG", Amount: dec("50.00"), Currency: "EUR", DueOn: dp("2026-11-25")},
		},
		Receivables: []recport.Receivable{{ID: uuid.New(), OwnerID: owner, Title: "Boris", Currency: "EUR",
			ExpectedBy: dp("2026-11-20"), Outstanding: decp("40.00")}},
	})
	if f.Now.String() != "3100" {
		t.Fatalf("now = %s, want the bank balances 3100", f.Now)
	}
	if f.DueOut.String() != "-147" || f.DueIn.String() != "40" {
		t.Fatalf("due = in %s, out %s; want 40, -147", f.DueIn, f.DueOut)
	}
	if got := f.Total[0].Balance; !got.Equal(f.Now.Add(f.DueIn).Add(f.DueOut)) || got.String() != "2993" {
		t.Fatalf("total today = %s, want now + due = 2993", got)
	}
	if got := f.Total[5].Balance.String(); got != "2943" {
		t.Fatalf("total on the 25th = %s, want 2943 (the later invoice)", got)
	}
	// Each account says its own «now» too; the drifting one is not projected and has none.
	for _, a := range f.Accounts {
		want := map[uuid.UUID]string{joint: "3000", own: "100"}[a.ID]
		if (a.Now == nil) != (want == "") || (a.Now != nil && a.Now.String() != want) {
			t.Errorf("%s: now = %v, want %q", a.Name, a.Now, want)
		}
	}
}
