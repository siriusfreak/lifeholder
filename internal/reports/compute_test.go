package reports

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var (
	userA = uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	userB = uuid.MustParse("00000000-0000-0000-0000-00000000000b")
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// bk builds a booking; shared marks a household account.
func bk(owner uuid.UUID, shared bool, on, amount, cat string) finport.Outflow {
	return finport.Outflow{ID: uuid.New(), OwnerID: owner, Shared: shared, BookingDate: day(on), Amount: d(amount),
		Currency: "EUR", CategoryKey: cat, Name: "Händler " + cat, MerchantName: "Händler " + cat}
}

func findNode(s Sankey, id string) (Node, bool) {
	for _, n := range s.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return Node{}, false
}

// checkFlows asserts that every inner node passes on exactly what it gets, and that the right
// side minus reserves and money back equals income: nothing counted twice or lost.
func checkFlows(t *testing.T, r Review) {
	t.Helper()
	in, out := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	for _, l := range r.Sankey.Links {
		if l.Value.Sign() <= 0 {
			t.Fatalf("non-positive link %+v", l)
		}
		out[l.Source] = out[l.Source].Add(l.Value)
		in[l.Target] = in[l.Target].Add(l.Value)
	}
	for _, n := range r.Sankey.Nodes {
		if in[n.ID].Sign() > 0 && out[n.ID].Sign() > 0 && !in[n.ID].Equal(out[n.ID]) {
			t.Fatalf("node %s: in %s ≠ out %s", n.ID, in[n.ID], out[n.ID])
		}
	}
	right := decimal.Zero
	for _, n := range r.Sankey.Nodes {
		switch n.Kind {
		case NodeCategory, NodeInvested, NodeKept:
			right = right.Add(n.Value)
		case NodeReserves, NodeRefunds:
			right = right.Sub(n.Value)
		}
	}
	if !right.Equal(r.Totals.Income) {
		t.Fatalf("categories + invested + kept − reserves − refunds = %s, income %s", right, r.Totals.Income)
	}
	if !r.Totals.Income.Sub(r.Totals.Spending).Equal(r.Totals.Saved) {
		t.Fatalf("saved %s ≠ income %s − spending %s", r.Totals.Saved, r.Totals.Income, r.Totals.Spending)
	}
}

// spend is a review's spending line of a top-level category (zero when there is none).
func spend(r Review, key string) decimal.Decimal {
	for _, c := range r.Spending {
		if c.Key == key {
			return c.Amount
		}
	}
	return decimal.Zero
}

func TestParsePeriod(t *testing.T) {
	p, err := ParsePeriod("2026-10")
	if err != nil || p.Kind != PeriodMonth || !p.From.Equal(day("2026-10-01")) || !p.To.Equal(day("2026-10-31")) ||
		p.String() != "2026-10" || p.Previous().String() != "2026-09" || p.LastYear().String() != "2025-10" {
		t.Fatalf("month %+v %v", p, err)
	}
	if p, err := ParsePeriod("2026-01"); err != nil || p.Previous().String() != "2025-12" {
		t.Fatalf("january %+v %v", p, err)
	}
	y, err := ParsePeriod("2025")
	if err != nil || y.Kind != PeriodYear || !y.To.Equal(day("2025-12-31")) || y.Previous().String() != "2024" {
		t.Fatalf("year %+v %v", y, err)
	}
	for _, bad := range []string{"", "26", "2026-13", "1999", "2026-1", "abcd"} {
		if _, err := ParsePeriod(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}

// Transfers between own accounts and loans count nowhere; a refund nets into its purchase's
// category on its own day, also when the purchase predates the window; flows add up to the cent.
func TestComputeNetting(t *testing.T) {
	purchase := bk(userA, true, "2025-08-10", "-120.00", "shopping.electronics") // outside the window
	refund := bk(userA, true, "2026-10-12", "45.50", "income.refunds")
	refund.StoryNet, refund.StoryAnchor = finport.StoryNetPurchase, purchase.ID
	reimb := bk(userA, false, "2026-10-20", "30.00", "income.reimbursement")
	dinner := bk(userA, false, "2026-10-19", "-90.00", "dining.restaurant")
	reimb.StoryNet, reimb.StoryAnchor = finport.StoryNetPurchase, dinner.ID
	loanOut := bk(userA, false, "2026-10-02", "-200.00", "transfers.people")
	loanOut.StoryNet = finport.StoryNetNone
	loanBack := bk(userA, false, "2026-10-25", "200.00", "transfers.people")
	loanBack.StoryNet = finport.StoryNetNone
	out := bk(userA, true, "2026-10-03", "-500.00", "transfers.internal")
	out.IsTransfer = true
	in := bk(userA, false, "2026-10-04", "500.00", "transfers.internal")
	in.IsTransfer = true
	usd := bk(userA, false, "2026-10-05", "-10.00", "dining")
	usd.Currency = "USD"
	books := []finport.Outflow{
		bk(userA, true, "2026-10-01", "3000.00", "income.salary"),
		bk(userA, true, "2026-10-05", "-1200.00", "housing.rent"),
		bk(userA, true, "2026-10-06", "-250.40", "groceries.supermarket"),
		bk(userA, true, "2026-10-07", "-300.00", "savings.investment"),
		bk(userA, false, "2026-10-08", "-19.99", ""),
		refund, reimb, dinner, loanOut, loanBack, out, in, usd,
	}
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"),
		Bookings: books, Anchors: []finport.Outflow{purchase}})
	if r.Partial {
		t.Fatal("October is over")
	}
	want := map[string]string{"housing": "1200.00", "groceries": "250.40", "dining": "60.00", "uncategorized": "19.99",
		"shopping": "-45.50"}
	if len(r.Spending) != len(want) {
		t.Fatalf("spending %+v", r.Spending)
	}
	for _, l := range r.Spending {
		if want[l.Key] != l.Amount.StringFixed(2) {
			t.Fatalf("%s = %s, want %s", l.Key, l.Amount, want[l.Key])
		}
	}
	if r.Totals.Income.StringFixed(2) != "3000.00" || r.Totals.Spending.StringFixed(2) != "1484.89" ||
		r.Totals.Invested.StringFixed(2) != "300.00" || r.Totals.Saved.StringFixed(2) != "1515.11" ||
		r.Totals.Rate == nil || *r.Totals.Rate != 50.5 {
		t.Fatalf("totals %+v", r.Totals)
	}
	if n, ok := findNode(r.Sankey, "refunds"); !ok || n.Value.StringFixed(2) != "45.50" {
		t.Fatalf("refunds node %+v", r.Sankey.Nodes)
	}
	if n, ok := findNode(r.Sankey, "kept"); !ok || n.Value.StringFixed(2) != "1215.11" {
		t.Fatalf("kept node %+v", n)
	}
	if _, ok := findNode(r.Sankey, "category:shopping"); ok {
		t.Fatal("a category that got money back has no outflow")
	}
	checkFlows(t, r)
	// The merchant of a refund is the purchase's.
	for _, m := range r.Merchant {
		if m.Name == "Händler shopping.electronics" {
			t.Fatalf("net-negative merchant listed: %+v", m)
		}
	}
}

// The household scope keeps shared bookings only, and nets a shared refund only against a shared
// purchase; the caller's own scope keeps their own bookings.
func TestComputeScopes(t *testing.T) {
	privPurchase := bk(userA, false, "2026-10-02", "-80.00", "shopping.clothing")
	sharedRefund := bk(userA, true, "2026-10-09", "80.00", "income.refunds")
	sharedRefund.StoryNet, sharedRefund.StoryAnchor = finport.StoryNetPurchase, privPurchase.ID
	books := []finport.Outflow{
		bk(userA, true, "2026-10-01", "2000.00", "income.salary"),
		bk(userB, true, "2026-10-01", "1800.00", "income.salary"),
		bk(userB, true, "2026-10-04", "-400.00", "groceries"),
		bk(userA, false, "2026-10-04", "-70.00", "leisure"),
		privPurchase, sharedRefund,
	}
	in := Input{Period: MonthPeriod(2026, 10), Viewer: userA, Today: day("2026-11-21"), Bookings: books}
	in.Scope = ListHousehold
	h := Compute(in)
	if h.Totals.Income.StringFixed(2) != "3880.00" || h.Totals.Spending.StringFixed(2) != "400.00" {
		t.Fatalf("household %+v %+v", h.Totals, h.Income)
	}
	for _, l := range h.Spending {
		if l.Key == "leisure" || l.Key == "shopping" {
			t.Fatalf("private spending in the household view: %+v", l)
		}
	}
	checkFlows(t, h)
	in.Scope = ListMine
	m := Compute(in)
	// Own bookings: A's salary, A's leisure, the clothing bought and refunded (net 0).
	if m.Totals.Income.StringFixed(2) != "2000.00" || m.Totals.Spending.StringFixed(2) != "70.00" {
		t.Fatalf("mine %+v", m.Totals)
	}
	checkFlows(t, m)
	in.Scope = ListAll
	a := Compute(in)
	if a.Totals.Income.StringFixed(2) != "3800.00" || a.Totals.Spending.StringFixed(2) != "470.00" {
		t.Fatalf("all %+v", a.Totals)
	}
	checkFlows(t, a)
}

// Spending above income draws on reserves; flows still balance.
func TestComputeDeficit(t *testing.T) {
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-10-15"),
		Bookings: []finport.Outflow{
			bk(userA, false, "2026-10-01", "1000.00", "income.salary"),
			bk(userA, false, "2026-10-02", "-1400.00", "travel.flights"),
			bk(userA, false, "2026-10-03", "-100.00", "savings.deposit"),
		}})
	if !r.Partial || r.Totals.Saved.StringFixed(2) != "-400.00" || r.Totals.Rate == nil || *r.Totals.Rate != -40 {
		t.Fatalf("totals %+v partial %v", r.Totals, r.Partial)
	}
	if n, ok := findNode(r.Sankey, "reserves"); !ok || n.Value.StringFixed(2) != "500.00" {
		t.Fatalf("reserves %+v", r.Sankey.Nodes)
	}
	if _, ok := findNode(r.Sankey, "kept"); ok {
		t.Fatal("nothing was kept")
	}
	checkFlows(t, r)
	// No income: no rate.
	r = Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA,
		Bookings: []finport.Outflow{bk(userA, false, "2026-10-02", "-10.00", "dining")}})
	if r.Totals.Rate != nil {
		t.Fatalf("rate without income %v", *r.Totals.Rate)
	}
	checkFlows(t, r)
}

// Changes against the previous month and the same month last year; a category above its usual
// month and a payment far above the usual ticket are unusual; months before the bank data have
// no comparison.
func TestComputeChangesAndUnusual(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ { // Oct 2025 … Sep 2026: groceries 300 a month in three tickets
		on := time.Date(2025, time.Month(9+m), 5, 0, 0, 0, 0, time.UTC)
		books = append(books, bk(userA, false, on.Format(time.DateOnly), "2000.00", "income.salary"))
		for range 3 {
			books = append(books, bk(userA, false, on.Format(time.DateOnly), "-100.00", "groceries"))
		}
		books = append(books, bk(userA, false, on.Format(time.DateOnly), "-40.00", "dining"))
	}
	books = append(books,
		bk(userA, false, "2026-10-05", "2000.00", "income.salary"),
		bk(userA, false, "2026-10-06", "-100.00", "groceries"),
		bk(userA, false, "2026-10-07", "-650.00", "groceries"), // a party: 6.5 × the usual ticket
		bk(userA, false, "2026-10-08", "-40.00", "dining"),
	)
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-02"), Bookings: books})
	if !r.Previous.Covered || r.LastYear == nil || !r.LastYear.Covered {
		t.Fatalf("coverage prev %+v last %+v", r.Previous, r.LastYear)
	}
	if len(r.Changes) != 2 || r.Changes[0].Key != "groceries" || r.Changes[0].Delta.StringFixed(2) != "450.00" ||
		r.Changes[0].Against != "previous" || r.Changes[1].Against != "last_year" {
		t.Fatalf("changes %+v", r.Changes)
	}
	var cat, booking bool
	for _, u := range r.Unusual {
		switch {
		case u.Kind == UnusualCategory && u.Key == "groceries" && u.Baseline.StringFixed(2) == "300.00":
			cat = true
		case u.Kind == UnusualBooking && u.Amount.StringFixed(2) == "650.00" && u.Baseline.StringFixed(2) == "100.00":
			booking = true
		default:
			t.Fatalf("unexpected unusual %+v", u)
		}
	}
	if !cat || !booking {
		t.Fatalf("unusual %+v", r.Unusual)
	}
	for _, l := range r.Spending {
		if l.Key == "groceries" && (l.Previous == nil || l.Previous.StringFixed(2) != "300.00" || l.LastYear == nil) {
			t.Fatalf("groceries line %+v", l)
		}
	}
	// Data that starts this month: nothing to compare with, nothing unusual.
	r = Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Bookings: books[len(books)-4:]})
	if r.Previous.Covered || r.LastYear.Covered || len(r.Changes) != 0 || len(r.Unusual) != 0 {
		t.Fatalf("no history %+v %+v %+v", r.Previous, r.Changes, r.Unusual)
	}
	checkFlows(t, r)
}

// The year review: twelve months, the largest payments, and gross pay → taxes, social, bAV → net
// salary; a spouse's wages reach the household view only when shared.
func TestComputeYearPayroll(t *testing.T) {
	books := []finport.Outflow{
		bk(userA, true, "2025-03-31", "2500.00", "income.salary"),
		bk(userA, true, "2025-04-30", "2500.00", "income.salary"),
		bk(userB, true, "2025-04-30", "2000.00", "income.salary"),
		bk(userA, true, "2025-05-03", "-1800.00", "travel.flights"),
		bk(userA, true, "2025-05-04", "-150.00", "groceries"),
	}
	wages := []payport.WageSummary{
		{PersonID: userA, Year: 2025, TaxableGross: d("8000"), GrossPay: d("8100"), WithheldTax: d("1250"),
			SocialContrib: d("1698"), PensionDeferral: d("100"), Visibility: scope.Household},
		{PersonID: userB, Year: 2025, TaxableGross: d("3500"), GrossPay: d("3500"), WithheldTax: d("400"),
			SocialContrib: d("730"), Visibility: scope.Private},
	}
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books, Wages: wages}
	r := Compute(in)
	if len(r.Months) != 12 || r.Months[3].Income.StringFixed(2) != "4500.00" || r.LastYear != nil {
		t.Fatalf("months %+v", r.Months)
	}
	if len(r.Payroll) != 2 || r.Payroll[0].PersonID != userA || r.Payroll[0].Net.StringFixed(2) != "5052.00" ||
		r.Payroll[0].Taxes.StringFixed(2) != "1250.00" || r.Payroll[0].Social.StringFixed(2) != "1698.00" {
		t.Fatalf("payroll %+v", r.Payroll)
	}
	// The review reads the generic amounts only (ADR 0007 §4): a summary of another country's pack,
	// its own figures under its own keys and none of the German fields, goes from gross to net the
	// same way. (What a German year's amounts hold, a Firmenzahler's subsidy left out of the social
	// contributions among it, is the German pack's: internal/payroll, TestGermanSummaryGenericAmounts.)
	nl := []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("60000"), GrossPay: d("63000"),
		WithheldTax: d("18000"), SocialContrib: d("0"), PensionDeferral: d("3000"), Visibility: scope.Household,
		Figures: map[string]decimal.Decimal{"nl:loonheffing": d("18000"), "nl:pension_employee": d("3000")}}}
	if fr := Compute(Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Wages: nl}); len(fr.Payroll) != 1 ||
		fr.Payroll[0].Gross.StringFixed(2) != "63000.00" || fr.Payroll[0].Taxes.StringFixed(2) != "18000.00" ||
		!fr.Payroll[0].Social.IsZero() || fr.Payroll[0].BAV.StringFixed(2) != "3000.00" || fr.Payroll[0].Net.StringFixed(2) != "42000.00" {
		t.Fatalf("generic payroll %+v", fr.Payroll)
	}
	// Net from payslips 5052 + 2370 = 7422; booked 7000: 422 not on these accounts.
	if n, ok := findNode(r.Sankey, "deduction:unbooked"); !ok || n.Value.StringFixed(2) != "422.00" {
		t.Fatalf("unbooked %+v", r.Sankey.Nodes)
	}
	if n, ok := findNode(r.Sankey, "gross:"+userA.String()); !ok || n.Column != 0 || n.Value.StringFixed(2) != "8100.00" {
		t.Fatalf("gross A %+v", n)
	}
	if n, ok := findNode(r.Sankey, "hub"); !ok || n.Column != 2 {
		t.Fatalf("hub %+v", n)
	}
	// Rent paid every month is no «largest payment».
	for m := 1; m <= 6; m++ {
		in.Bookings = append(in.Bookings, bk(userA, true, fmt.Sprintf("2025-%02d-01", m), "-1300.00", "housing.rent"))
	}
	r = Compute(in)
	var largest bool
	for _, u := range r.Unusual {
		if u.Key == "housing" {
			t.Fatalf("recurring rent listed as a largest payment: %+v", u)
		}
		if u.Kind == UnusualBooking && u.Amount.StringFixed(2) == "1800.00" {
			largest = true
		}
	}
	if !largest {
		t.Fatalf("largest payments %+v", r.Unusual)
	}
	checkFlows(t, r)

	in.Scope = ListHousehold
	h := Compute(in)
	if len(h.Payroll) != 1 || h.Payroll[0].PersonID != userA {
		t.Fatalf("B's private wages in the household view: %+v", h.Payroll)
	}
	// A's net 5052 < booked 7000: the rest is salary no payslip in view explains.
	if n, ok := findNode(h.Sankey, "extra"); !ok || n.Value.StringFixed(2) != "1948.00" {
		t.Fatalf("extra %+v", h.Sankey.Nodes)
	}
	checkFlows(t, h)
	in.Scope = ListMine
	if m := Compute(in); len(m.Payroll) != 1 || m.Payroll[0].PersonID != userA {
		t.Fatalf("mine payroll %+v", m.Payroll)
	}
}

// A private loan story (lent from the joint account, repaid on a private one) nets nothing in the
// household view: the owner, who sees the story, gets the same household figures as the spouse,
// who does not; a shared loan story counts nowhere for both.
func TestComputeHouseholdLoanStory(t *testing.T) {
	lent := bk(userA, true, "2026-10-02", "-500.00", "transfers.people")
	groceries := bk(userB, true, "2026-10-03", "-100.00", "groceries")
	salary := bk(userA, true, "2026-10-01", "3000.00", "income.salary")
	ownerView := lent
	ownerView.StoryNet = finport.StoryNetNone // the owner's private story row
	in := Input{Period: MonthPeriod(2026, 10), Scope: ListHousehold, Today: day("2026-11-21")}
	in.Viewer, in.Bookings = userA, []finport.Outflow{salary, groceries, ownerView}
	owner := Compute(in)
	in.Viewer, in.Bookings = userB, []finport.Outflow{salary, groceries, lent}
	spouse := Compute(in)
	if owner.Totals.Spending.StringFixed(2) != "600.00" || spouse.Totals.Spending.StringFixed(2) != "600.00" {
		t.Fatalf("household spending: owner %s, spouse %s", owner.Totals.Spending, spouse.Totals.Spending)
	}
	checkFlows(t, owner)
	// In the owner's own view the private story nets the loan out.
	in.Viewer, in.Scope, in.Bookings = userA, ListAll, []finport.Outflow{salary, groceries, ownerView}
	if a := Compute(in); a.Totals.Spending.StringFixed(2) != "100.00" {
		t.Fatalf("owner's view %s", a.Totals.Spending)
	}
	// A shared story nets in the household view too, for both.
	shared := ownerView
	shared.StoryShared = true
	in.Scope, in.Bookings = ListHousehold, []finport.Outflow{salary, groceries, shared}
	if h := Compute(in); h.Totals.Spending.StringFixed(2) != "100.00" {
		t.Fatalf("shared loan story %s", h.Totals.Spending)
	}
	// A refund by a private story does not net in the household view either.
	buy := bk(userA, true, "2026-10-04", "-80.00", "shopping")
	back := bk(userA, true, "2026-10-09", "80.00", "income.refunds")
	back.StoryNet, back.StoryAnchor = finport.StoryNetPurchase, buy.ID
	in.Bookings = []finport.Outflow{salary, buy, back}
	if h := Compute(in); h.Totals.Income.StringFixed(2) != "3080.00" || h.Totals.Spending.StringFixed(2) != "80.00" {
		t.Fatalf("private refund story %+v", h.Totals)
	}
	back.StoryShared = true
	in.Bookings = []finport.Outflow{salary, buy, back}
	if h := Compute(in); h.Totals.Income.StringFixed(2) != "3000.00" || h.Totals.Spending.Sign() != 0 {
		t.Fatalf("shared refund story %+v", h.Totals)
	}
}

// Line 3 and the Steuer-Brutto already leave the bAV out: it is added back to the gross pay, never
// subtracted twice from the net; a Gesamt-Brutto base (BAVInGross) still contains it.
func TestComputePayrollBAVNotTwice(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "2966.67", "income.salary"))
	}
	wages := []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("57600"), GrossPay: d("60000"),
		WithheldTax: d("10000"), SocialContrib: d("12000"), PensionDeferral: d("2400"), Visibility: scope.Household}}
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books, Wages: wages}
	r := Compute(in)
	if len(r.Payroll) != 1 || r.Payroll[0].Gross.StringFixed(2) != "60000.00" || r.Payroll[0].Net.StringFixed(2) != "35600.00" {
		t.Fatalf("payroll %+v", r.Payroll)
	}
	// 12 × 2966.67 = 35600.04: four cents of salary no payslip explains, not the bAV again.
	if n, ok := findNode(r.Sankey, "extra"); !ok || n.Value.StringFixed(2) != "0.04" {
		t.Fatalf("extra %+v", r.Sankey.Nodes)
	}
	checkFlows(t, r)
	// Payslips summed with their Gesamt-Brutto (60000, bAV inside): the same net.
	in.Wages[0].Gross, in.Wages[0].BAVInGross = d("60000"), d("2400")
	if r := Compute(in); r.Payroll[0].Gross.StringFixed(2) != "60000.00" || r.Payroll[0].Net.StringFixed(2) != "35600.00" {
		t.Fatalf("gesamt-brutto payroll %+v", r.Payroll)
	}
}

func ptr(v decimal.Decimal) *decimal.Decimal { return &v }

// The employer paying back a conference ticket, once finance's stories run categorised it and
// netted it against the payment, is neither salary no payslip explains nor spending on work.
// Synthetic values.
func TestComputeEmployerReimbursementNetted(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "2966.67", "income.salary"))
	}
	ticket := bk(userA, true, "2025-10-20", "-2571.18", "work.training")
	back := bk(userA, true, "2025-11-10", "2571.18", "income.salary")
	books = append(books, ticket, back)
	wages := []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("57600"), GrossPay: d("60000"),
		WithheldTax: d("10000"), SocialContrib: d("12000"), PensionDeferral: d("2400"), Visibility: scope.Household}}
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books, Wages: wages}
	// Before: the reimbursement passes for salary without a payslip, and the ticket for spending.
	before := Compute(in)
	if n, ok := findNode(before.Sankey, "extra"); !ok || n.Value.StringFixed(2) != "2571.22" {
		t.Fatalf("extra before %+v", n)
	}
	if _, ok := findNode(before.Sankey, "category:work"); !ok {
		t.Fatalf("no work spending before: %+v", before.Sankey.Nodes)
	}
	// After the stories run: income.reimbursement, netted against the ticket.
	books[len(books)-1].CategoryKey = finport.CategoryReimbursement
	books[len(books)-1].StoryNet, books[len(books)-1].StoryAnchor = finport.StoryNetPurchase, ticket.ID
	r := Compute(in)
	if n, ok := findNode(r.Sankey, "extra"); !ok || n.Value.StringFixed(2) != "0.04" {
		t.Fatalf("extra after %+v", n)
	}
	if _, ok := findNode(r.Sankey, "category:work"); ok {
		t.Fatalf("work still spent: %+v", r.Sankey.Nodes)
	}
	for _, l := range r.Income {
		if l.Key != incomeSalary {
			t.Fatalf("income %+v", r.Income)
		}
	}
	checkFlows(t, r)
}

// RSU vests are in the gross (and so the net) but delivered as shares to the plan's depot: that
// part of the net flows to the shares node, not «not on these accounts». The payslip says value −
// sell to cover; the plan's own record, when imported, says it exactly. Synthetic values.
func TestComputePayrollVestShares(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "3525.00", "income.salary"))
	}
	books = append(books, bk(userA, true, "2025-06-10", "-900.00", "groceries"))
	// Gross 100000 (a 20000 vest inside), taxes 30000, social 16600: net 53400.
	wages := []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("100000"), GrossPay: d("100000"),
		WithheldTax: d("30000"), SocialContrib: d("16600"), Visibility: scope.Household}}
	slip := uuid.New()
	vest := payport.EquityVest{PersonID: userA, PayslipID: slip, Period: day("2025-05-01"), Amount: d("20000"),
		Kind: payport.EquityRSU, SoldToCover: ptr(d("9000")), Visibility: scope.Household}
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books,
		Wages: wages, Vests: []payport.EquityVest{vest}}
	node := func(r Review, id string) string {
		t.Helper()
		if n, ok := findNode(r.Sankey, id); ok {
			return n.Value.StringFixed(2) + "|" + n.Key
		}
		return "-"
	}

	// Payslip only: 20000 − 9000 sold to cover = 11000 in shares; 53400 − 11000 − 42300 booked = 100.
	r := Compute(in)
	if len(r.Payroll) != 1 || r.Payroll[0].Shares.StringFixed(2) != "11000.00" || r.Payroll[0].Plan != "" {
		t.Fatalf("payroll %+v", r.Payroll)
	}
	if got := node(r, "shares"); got != "11000.00|" {
		t.Fatalf("shares %s", got)
	}
	if n, _ := findNode(r.Sankey, "shares"); n.Kind != NodeShares || n.Column != 2 {
		t.Fatalf("shares node %+v", n)
	}
	if got := node(r, "deduction:unbooked"); got != "100.00|unbooked" {
		t.Fatalf("unbooked %s", got)
	}
	checkFlows(t, r)
	// The vests change no bank figure: income is the booked salary.
	if r.Totals.Income.StringFixed(2) != "42300.00" {
		t.Fatalf("income %s", r.Totals.Income)
	}

	// The plan's record: 100 shares at 201 €, 45 sold to cover → 55 × 201 = 11055 at EquatePlus.
	tr := investport.VestTranche{PersonID: userA, PayslipID: slip, Period: vest.Period, Value: vest.Amount,
		Record: &investport.VestRecord{Shares: d("100"), PriceEUR: d("201"), ValueEUR: d("20100")},
		Lots:   []investport.BasisLot{{Kind: investport.LotVest, Broker: "equateplus", Quantity: d("100")}},
		Sales: []investport.BasisSale{{Quantity: d("45"), ProceedsEUR: d("9040"), SellToCover: true},
			{Quantity: d("10"), ProceedsEUR: d("2100")}}, // a later own sale: not the vest's
		Visibility: scope.Household}
	in.Tranches = []investport.VestTranche{tr}
	r = Compute(in)
	if got := node(r, "shares"); got != "11055.00|equateplus" || r.Payroll[0].Plan != "equateplus" {
		t.Fatalf("plan shares %s %+v", got, r.Payroll)
	}
	if got := node(r, "deduction:unbooked"); got != "45.00|unbooked" {
		t.Fatalf("unbooked %s", got)
	}
	checkFlows(t, r)
	// Net settlement: the plan withheld 45 shares instead of selling them.
	in.Tranches[0].Sales, in.Tranches[0].NetSettled = nil, d("45")
	if r := Compute(in); node(r, "shares") != "11055.00|equateplus" {
		t.Fatalf("net settled shares %s", node(r, "shares"))
	}
	// The plan's export without the sell-to-cover rows: its value less the payslip's credit.
	in.Tranches[0].NetSettled = decimal.Zero
	if r := Compute(in); node(r, "shares") != "11100.00|equateplus" {
		t.Fatalf("record − payslip sell to cover %s", node(r, "shares"))
	}

	// The household view: a private depot record shapes nothing, the shared payslip still counts.
	in.Tranches[0].Visibility = scope.Private
	in.Scope = ListHousehold
	h := Compute(in)
	if got := node(h, "shares"); got != "11000.00|" {
		t.Fatalf("household shares %s", got)
	}
	checkFlows(t, h)
	// A private payslip's vest is not in the household view (its wages are not either).
	in.Vests[0].Visibility = scope.Private
	in.Wages[0].Visibility = scope.Private
	if h := Compute(in); len(h.Payroll) != 0 || node(h, "shares") != "-" {
		t.Fatalf("private vest in the household view %+v %s", h.Payroll, node(h, "shares"))
	}
	in.Scope = ListAll
	in.Vests[0].Visibility, in.Wages[0].Visibility, in.Tranches = scope.Household, scope.Household, nil

	// An inferred vest the plan does not confirm, and a vest of another year, count nowhere.
	in.Vests = []payport.EquityVest{{PersonID: userA, PayslipID: uuid.New(), Period: day("2025-08-01"), Amount: d("5000"),
		Inferred: true, Visibility: scope.Household},
		{PersonID: userA, PayslipID: uuid.New(), Period: day("2024-11-01"), Amount: d("5000"), Visibility: scope.Household}}
	if r := Compute(in); node(r, "shares") != "-" || node(r, "deduction:unbooked") != "11100.00|unbooked" {
		t.Fatalf("inferred %s %s", node(r, "shares"), node(r, "deduction:unbooked"))
	}
	// An ESPP purchase: its benefit (the discount) is delivered as shares.
	in.Vests = []payport.EquityVest{{PersonID: userA, PayslipID: uuid.New(), Period: day("2025-08-01"), Amount: d("600"),
		Kind: payport.EquityPurchase, Visibility: scope.Household}}
	if r := Compute(in); node(r, "shares") != "600.00|" {
		t.Fatalf("espp %s", node(r, "shares"))
	}

	// Shares above what the bank data leaves: the booked salary beyond the cash net is salary no
	// payslip explains; every node still balances.
	in.Vests = []payport.EquityVest{vest}
	in.Vests[0].SoldToCover = nil
	r = Compute(in)
	if node(r, "shares") != "20000.00|" || node(r, "extra") != "8900.00|" || node(r, "deduction:unbooked") != "-" {
		t.Fatalf("shares above the cash net %s %s", node(r, "shares"), node(r, "extra"))
	}
	checkFlows(t, r)
}

// One payslip with several share lines: payroll emits a vest per line, the plan's record is the
// month's total and counts once; an ESPP purchase never takes the RSU's record.
func TestComputePayrollVestSharesOnePayslip(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "3525.00", "income.salary"))
	}
	slip := uuid.New()
	tr := investport.VestTranche{PersonID: userA, PayslipID: slip, Period: day("2025-05-01"), Value: d("20000"),
		Record:     &investport.VestRecord{Shares: d("100"), PriceEUR: d("200"), ValueEUR: d("20000")},
		Lots:       []investport.BasisLot{{Kind: investport.LotVest, Broker: "equateplus", Quantity: d("100")}},
		Sales:      []investport.BasisSale{{Quantity: d("45"), ProceedsEUR: d("9000"), SellToCover: true}},
		Visibility: scope.Household}
	vest := func(kind, amount string) payport.EquityVest {
		return payport.EquityVest{PersonID: userA, PayslipID: slip, Period: day("2025-05-01"), Amount: d(amount),
			Kind: kind, Visibility: scope.Household}
	}
	// Net = gross − 46600 taxes and social; 42300 booked.
	in := func(gross string, vests ...payport.EquityVest) Input {
		return Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books,
			Wages: []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d(gross), GrossPay: d(gross),
				WithheldTax: d("30000"), SocialContrib: d("16600"), Visibility: scope.Household}},
			Vests: vests, Tranches: []investport.VestTranche{tr}}
	}
	check := func(name string, r Review, shares, unbooked string) {
		t.Helper()
		n, _ := findNode(r.Sankey, "shares")
		u, _ := findNode(r.Sankey, "deduction:unbooked")
		if _, extra := findNode(r.Sankey, "extra"); n.Value.StringFixed(2) != shares || u.Value.StringFixed(2) != unbooked || extra {
			t.Fatalf("%s: shares %s unbooked %s extra %v", name, n.Value, u.Value, extra)
		}
		checkFlows(t, r)
	}
	// RSU 20000 + ESPP 600: 55 × 200 = 11000 from the record, 600 from the payslip; net 54000.
	check("rsu+espp", Compute(in("100600", vest(payport.EquityRSU, "20000"), vest(payport.EquityPurchase, "600"))), "11600.00", "100.00")
	check("espp+rsu", Compute(in("100600", vest(payport.EquityPurchase, "600"), vest(payport.EquityRSU, "20000"))), "11600.00", "100.00")
	// Two RSU grants vesting together: the record (the month's total) counts once.
	check("two rsu", Compute(in("100000", vest(payport.EquityRSU, "15000"), vest(payport.EquityRSU, "5000"))), "11000.00", "100.00")
	// A kind the line does not say is no purchase: the record covers it as well.
	check("rsu+unknown", Compute(in("100000", vest(payport.EquityRSU, "15000"), vest("", "5000"))), "11000.00", "100.00")
}

// The tax-free §3 Nr. 39 part is in the vest's value but not in the gross (nor the net): it is not
// taken out of the net as shares.
func TestComputePayrollVestSharesTaxFree(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "3525.00", "income.salary"))
	}
	slip := uuid.New()
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books,
		Wages: []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("100000"), GrossPay: d("100000"),
			WithheldTax: d("30000"), SocialContrib: d("16600"), Visibility: scope.Household}},
		Vests: []payport.EquityVest{{PersonID: userA, PayslipID: slip, Period: day("2025-05-01"), Amount: d("20000"),
			Kind: payport.EquityRSU, SoldToCover: ptr(d("9000")), TaxFree: ptr(d("2000")), Visibility: scope.Household}}}
	shares := func(r Review) string {
		n, _ := findNode(r.Sankey, "shares")
		return n.Value.StringFixed(2)
	}
	// Payslip only: 20000 − 9000 − 2000 = 9000; 53400 − 9000 − 42300 = 2100 unbooked.
	r := Compute(in)
	if u, _ := findNode(r.Sankey, "deduction:unbooked"); shares(r) != "9000.00" || u.Value.StringFixed(2) != "2100.00" {
		t.Fatalf("payslip %s %s", shares(r), u.Value)
	}
	checkFlows(t, r)
	// The plan's record: 55 × 200 − 2000 = 9000.
	in.Tranches = []investport.VestTranche{{PersonID: userA, PayslipID: slip, Period: day("2025-05-01"), Value: d("20000"),
		Record:     &investport.VestRecord{Shares: d("100"), PriceEUR: d("200"), ValueEUR: d("20000")},
		Sales:      []investport.BasisSale{{Quantity: d("45"), ProceedsEUR: d("9000"), SellToCover: true}},
		Visibility: scope.Household}}
	if r := Compute(in); shares(r) != "9000.00" {
		t.Fatalf("record %s", shares(r))
	}
	// An ESPP discount fully covered by the Aktienfreibetrag never reached the net.
	in.Tranches = nil
	in.Vests = []payport.EquityVest{{PersonID: userA, PayslipID: slip, Period: day("2025-08-01"), Amount: d("600"),
		Kind: payport.EquityPurchase, TaxFree: ptr(d("600")), Visibility: scope.Household}}
	if _, ok := findNode(Compute(in).Sankey, "shares"); ok {
		t.Fatal("tax-free espp counted")
	}
}

// Subscription news: new ones, price changes and cancellations of the period, the monthly total of
// the active ones; the household view keeps shared subscriptions.
func TestComputeSubscriptions(t *testing.T) {
	first, cancelled, old := day("2026-10-03"), day("2026-10-20"), day("2025-01-01")
	subs := []subport.ReviewSubscription{
		{ID: uuid.New(), OwnerID: userA, Name: "Netflix", Cadence: "monthly", Status: "active", Amount: d("13.99"),
			Currency: "EUR", FirstCharge: &old, Visibility: scope.Private,
			PriceChanges: []subport.PriceChange{{On: day("2026-10-15"), Old: d("12.99"), New: d("13.99")}}},
		{ID: uuid.New(), OwnerID: userB, Name: "Haftpflicht", Cadence: "yearly", Status: "active", Amount: d("84.00"),
			Currency: "EUR", FirstCharge: &first, Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: userA, Name: "Zeitung", Cadence: "monthly", Status: "cancelled", Amount: d("9.00"),
			Currency: "EUR", FirstCharge: &old, CancelledOn: &cancelled, Visibility: scope.Household},
	}
	books := []finport.Outflow{bk(userA, false, "2025-10-01", "-5.00", "dining")} // the window's first day
	in := Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Subs: subs, Bookings: books}
	s := Compute(in).Subs
	if len(s.New) != 1 || s.New[0].Name != "Haftpflicht" || len(s.Changed) != 1 || s.Changed[0].OldAmount == nil ||
		s.Changed[0].OldAmount.StringFixed(2) != "12.99" || len(s.Cancelled) != 1 || s.Monthly.StringFixed(2) != "20.99" ||
		s.Active != 2 {
		t.Fatalf("subs %+v", s)
	}
	in.Scope = ListHousehold
	s = Compute(in).Subs
	if len(s.Changed) != 0 || s.Monthly.StringFixed(2) != "7.00" || s.Active != 1 {
		t.Fatalf("household subs %+v", s)
	}
}

// In the first months of bank data every running subscription has its first detected charge there:
// none of them is new until the data reaches one charge further back.
func TestComputeSubscriptionsNotNewAtDataStart(t *testing.T) {
	sep, oct := day("2026-09-05"), day("2026-10-05")
	subs := []subport.ReviewSubscription{
		{ID: uuid.New(), OwnerID: userA, Name: "Spotify", Cadence: "monthly", Status: "active", Amount: d("10.99"),
			Currency: "EUR", FirstCharge: &sep, Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: userA, Name: "Gym", Cadence: "monthly", Status: "active", Amount: d("30.00"),
			Currency: "EUR", FirstCharge: &oct, Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: userA, Name: "Kfz", Cadence: "yearly", Status: "active", Amount: d("400.00"),
			Currency: "EUR", FirstCharge: &oct, Visibility: scope.Household},
	}
	books := []finport.Outflow{bk(userA, true, "2026-09-01", "2000.00", "income.salary")} // the data starts in September
	in := Input{Period: MonthPeriod(2026, 9), Scope: ListAll, Viewer: userA, Subs: subs, Bookings: books}
	if s := Compute(in).Subs; len(s.New) != 0 {
		t.Fatalf("September, the first month of data: %+v", s.New)
	}
	// October: the data reaches a month back, so the gym is new; a yearly one cannot be told yet.
	in.Period = MonthPeriod(2026, 10)
	if s := Compute(in).Subs; len(s.New) != 1 || s.New[0].Name != "Gym" {
		t.Fatalf("October %+v", s.New)
	}
	// No bank data at all: nothing to compare with, nothing new.
	in.Bookings = nil
	if s := Compute(in).Subs; len(s.New) != 0 {
		t.Fatalf("without data %+v", s.New)
	}
}

// Many small categories fold into one node.
func TestComputeSankeyFold(t *testing.T) {
	books := []finport.Outflow{bk(userA, false, "2026-10-01", "5000.00", "income.salary")}
	for i, c := range []string{"housing", "groceries", "dining", "mobility", "insurance", "health", "leisure", "shopping",
		"travel", "subscriptions", "education", "donations"} {
		books = append(books, bk(userA, false, "2026-10-02", decimal.NewFromInt(int64(-100-i)).String(), c))
	}
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Bookings: books})
	cats := 0
	for _, n := range r.Sankey.Nodes {
		if n.Kind == NodeCategory {
			cats++
		}
	}
	if more, ok := findNode(r.Sankey, "category:more"); cats != sankeyCategories+1 || !ok ||
		more.Value.StringFixed(2) != "303.00" {
		t.Fatalf("fold: %d nodes, more %+v", cats, more)
	}
	checkFlows(t, r)
}

// A split booking (finance §9.47) counts part by part in the review and the Sankey, never more than
// the payment; in «mine» a shared booking's part named for a member is that member's.
func TestSplitBookingCountsByParts(t *testing.T) {
	salary := bk(userA, true, "2026-10-01", "1000", "income.salary")
	dm := bk(userA, true, "2026-10-10", "-30", "work")
	dm.Parts = []finport.OutflowPart{{CategoryKey: "groceries.drugstore", Amount: d("-6.05")},
		{CategoryKey: "work.equipment", Amount: d("-19.95")}, {CategoryKey: "groceries.supermarket", Amount: d("-4"), PersonID: userB}}
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{salary, dm}})
	checkFlows(t, r)
	if !r.Totals.Spending.Equal(d("30")) || !spend(r, "groceries").Equal(d("10.05")) || !spend(r, "work").Equal(d("19.95")) {
		t.Fatalf("spending %s, lines %+v", r.Totals.Spending, r.Spending)
	}
	mineA := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListMine, Viewer: userA, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{salary, dm}})
	mineB := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListMine, Viewer: userB, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{salary, dm}})
	checkFlows(t, mineA)
	if !mineA.Totals.Spending.Equal(d("26")) || !mineB.Totals.Spending.Equal(d("4")) {
		t.Fatalf("mine: A %s, B %s", mineA.Totals.Spending, mineB.Totals.Spending)
	}
}

// Money going out under an income category takes back income of that kind instead of counting as
// spending, like a refund lowers its purchase's category: what exceeds the period's income of the
// kind leaves a negative income line, drawn as money given back, never as spending under an income
// name.
func TestComputeIncomeCategoryOutflow(t *testing.T) {
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{
			bk(userA, false, "2026-10-01", "3000.00", "income.salary"),
			bk(userA, false, "2026-10-02", "-500.00", "income.salary"),
			bk(userA, false, "2026-10-03", "100.00", "income.other"),
			bk(userA, false, "2026-10-04", "-250.00", "income"),
			bk(userA, false, "2026-10-05", "-800.00", "housing.rent"),
		}})
	if r.Totals.Income.StringFixed(2) != "2350.00" || r.Totals.Spending.StringFixed(2) != "800.00" ||
		r.Totals.Saved.StringFixed(2) != "1550.00" {
		t.Fatalf("totals %+v", r.Totals)
	}
	if len(r.Spending) != 1 || r.Spending[0].Key != "housing" {
		t.Fatalf("spending %+v", r.Spending)
	}
	got := map[string]string{}
	for _, l := range r.Income {
		got[l.Key] = l.Amount.StringFixed(2)
	}
	if len(got) != 2 || got[incomeSalary] != "2500.00" || got[incomeOther] != "-150.00" {
		t.Fatalf("income %+v", r.Income)
	}
	for _, u := range r.Unusual {
		if top(u.Key) == "income" {
			t.Fatalf("an income reversal is not unusual spending: %+v", u)
		}
	}
	if n, ok := findNode(r.Sankey, "income_back:"+incomeOther); !ok || n.Kind != NodeIncomeBack || n.Value.StringFixed(2) != "150.00" {
		t.Fatalf("income back %+v %v", n, ok)
	}
	for _, n := range r.Sankey.Nodes {
		if n.Kind == NodeCategory && top(n.Key) == topIncome || n.ID == "income:"+incomeOther {
			t.Fatalf("income drawn as spending or as a source: %+v", n)
		}
	}
	checkFlows(t, r)

	// A month that only paid salary back: income below zero, no savings rate, every node balanced.
	r = Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{
			bk(userA, false, "2026-10-03", "900.00", "income.other"),
			bk(userA, false, "2026-10-28", "-2400.00", "income.salary"),
			bk(userA, false, "2026-10-05", "-500.00", "housing.rent"),
		}})
	if r.Totals.Income.StringFixed(2) != "-1500.00" || r.Totals.Spending.StringFixed(2) != "500.00" || r.Totals.Rate != nil {
		t.Fatalf("payback month %+v", r.Totals)
	}
	if n, _ := findNode(r.Sankey, "income_back:"+incomeSalary); n.Value.StringFixed(2) != "2400.00" {
		t.Fatalf("payback node %+v", r.Sankey.Nodes)
	}
	checkFlows(t, r)

	// A split part under an income category takes back income as well.
	split := bk(userA, false, "2026-10-06", "-100.00", "groceries")
	split.Parts = []finport.OutflowPart{{CategoryKey: "groceries", Amount: d("-60"), ItemIndex: -1},
		{CategoryKey: "income.salary", Amount: d("-40"), ItemIndex: -1}}
	r = Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"),
		Bookings: []finport.Outflow{bk(userA, false, "2026-10-01", "3000.00", "income.salary"), split}})
	if r.Totals.Income.StringFixed(2) != "2960.00" || r.Totals.Spending.StringFixed(2) != "60.00" {
		t.Fatalf("split %+v", r.Totals)
	}
	checkFlows(t, r)
}

// An RSU vest taxed «deduct from payroll» whose wage tax exceeds the month's cash pay: the payslip's
// payout is negative and the owner transfers it back to the employer (finance categorises that debit
// taxes.equity_wage_tax). The year review with the payslips draws the tax once, as gross → taxes: the
// payback lowers the booked salary instead of being spending, and no salary «without a payslip»
// appears. A month, or a view without the payslips, shows it as tax paid. Synthetic values.
func TestComputeVestTaxPayback(t *testing.T) {
	var books []finport.Outflow
	for m := 1; m <= 12; m++ {
		if m != 10 { // October's payout was negative: no credit
			books = append(books, bk(userA, true, fmt.Sprintf("2025-%02d-28", m), "3000.00", "income.salary"))
		}
	}
	payback := bk(userA, true, "2025-10-30", "-25000.00", finport.CategoryEquityWageTax)
	books = append(books, payback, bk(userA, true, "2025-06-10", "-900.00", "groceries"))
	// Gross 100000 with a 40000 vest kept whole as shares; taxes 40000, social 12000: net 48000, of
	// which 40000 shares and 8000 paid out = 11 × 3000 credited − 25000 paid back.
	wages := []payport.WageSummary{{PersonID: userA, Year: 2025, TaxableGross: d("100000"), GrossPay: d("100000"),
		WithheldTax: d("40000"), SocialContrib: d("12000"), Visibility: scope.Household}}
	vest := payport.EquityVest{PersonID: userA, PayslipID: uuid.New(), Period: day("2025-10-01"), Amount: d("40000"),
		Kind: payport.EquityRSU, Visibility: scope.Household}
	in := Input{Period: YearPeriod(2025), Scope: ListAll, Viewer: userA, Today: day("2026-01-02"), Bookings: books,
		Wages: wages, Vests: []payport.EquityVest{vest}}
	r := Compute(in)
	for _, id := range []string{"extra", "deduction:unbooked", "category:taxes"} {
		if n, ok := findNode(r.Sankey, id); ok {
			t.Fatalf("%s drawn: %+v", id, n)
		}
	}
	if n, _ := findNode(r.Sankey, "deduction:taxes"); n.Value.StringFixed(2) != "40000.00" {
		t.Fatalf("taxes %+v", n)
	}
	if r.Totals.Income.StringFixed(2) != "8000.00" || r.Totals.Spending.StringFixed(2) != "900.00" {
		t.Fatalf("year totals %+v", r.Totals)
	}
	if oct := r.Months[9]; oct.Income.StringFixed(2) != "-25000.00" || oct.Spending.Sign() != 0 {
		t.Fatalf("october in the year %+v", oct)
	}
	checkFlows(t, r)

	// Without the payslips in view (the household view of private payslips) it is tax paid.
	in.Wages[0].Visibility, in.Vests[0].Visibility, in.Scope = scope.Private, scope.Private, ListHousehold
	h := Compute(in)
	if len(h.Payroll) != 0 || h.Totals.Income.StringFixed(2) != "33000.00" || !spend(h, "taxes").Equal(d("25000")) {
		t.Fatalf("household %+v %+v", h.Totals, h.Spending)
	}
	checkFlows(t, h)

	// The month: tax paid, spending under taxes.
	in.Period, in.Scope, in.Today = MonthPeriod(2025, 10), ListAll, day("2025-11-20")
	m := Compute(in)
	if !m.Totals.Income.IsZero() || !spend(m, "taxes").Equal(d("25000")) {
		t.Fatalf("month %+v %+v", m.Totals, m.Spending)
	}
	checkFlows(t, m)
}
