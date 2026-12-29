package networth

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func d(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *time.Time { t := d(s); return &t }

func m(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func mp(s string) *decimal.Decimal { v := m(s); return &v }

func eq(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(m(want)) {
		t.Errorf("%s = %s, want %s", what, got.StringFixed(2), want)
	}
}

func TestKlarnaZeroPercentPlan(t *testing.T) {
	l := Liability{ID: uuid.New(), Kind: LiabilityInstallment, Name: "Sofa", Principal: m("100"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-09-15"), MatchText: "klarna"}
	p := BuildPlan(l)
	if len(p.Rows) != 3 {
		t.Fatalf("rows %d", len(p.Rows))
	}
	eq(t, "inst", p.Installment, "33.33")
	eq(t, "last", p.Rows[2].Payment, "33.34")
	eq(t, "rate", p.EffectiveRate, "0")
	eq(t, "interest", p.TotalInterest, "0")
	if !p.DebtFreeOn.Equal(d("2026-11-15")) {
		t.Errorf("debt free %v", p.DebtFreeOn)
	}
	// The plan's payments are matched from the bookings: two of three are paid.
	acc := uuid.New()
	bk := []finport.Booking{
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-09-15"), Amount: m("-33.33"), Name: "Klarna", Purpose: "Ratenkauf Rate 1/3"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-15"), Amount: m("-33.33"), Name: "KLARNA BANK AB", Purpose: "Rate 2/3"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-16"), Amount: m("-33.33"), Name: "Lidl"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-20"), Amount: m("-12.00"), Name: "Klarna"},
	}
	pays := MatchPayments([]Liability{l}, map[uuid.UUID]Plan{l.ID: p}, bk, time.Time{})[l.ID]
	if len(pays.Dates) != 2 || pays.Before != 0 || pays.BySchedule {
		t.Fatalf("payments %v", pays)
	}
	bal, ok := l.BalanceOn(p, pays, d("2026-11-01"))
	if !ok {
		t.Fatal("not open")
	}
	eq(t, "balance", bal, "33.34")
	if bal, ok := l.BalanceOn(p, pays, d("2026-08-01")); ok || !bal.IsZero() {
		t.Error("counted before it was opened")
	}
	if bal, _ := l.BalanceOn(p, pays, d("2026-09-01")); !bal.Equal(m("100")) {
		t.Errorf("opening balance %s", bal)
	}
	// Without a match text the schedule counts as paid on time.
	l.MatchText = ""
	bal, _ = l.BalanceOn(p, Payments{BySchedule: true}, d("2026-11-20"))
	eq(t, "on schedule", bal, "0")
}

func TestAnnuityLoan(t *testing.T) {
	l := Liability{ID: uuid.New(), Kind: LiabilityLoan, Principal: m("10000"), AnnualRate: mp("6"), Installments: 24, FirstDue: d("2026-01-31")}
	p := BuildPlan(l)
	eq(t, "installment", p.Installment, "443.21")
	if len(p.Rows) != 24 || !p.Rows[23].Balance.IsZero() {
		t.Fatalf("rows %d last %v", len(p.Rows), p.Rows[len(p.Rows)-1])
	}
	paid := decimal.Zero
	principal := decimal.Zero
	for _, r := range p.Rows {
		paid = paid.Add(r.Payment)
		principal = principal.Add(r.Principal)
	}
	eq(t, "principal repaid", principal, "10000")
	eq(t, "interest", paid.Sub(m("10000")), p.TotalInterest.StringFixed(2))
	eq(t, "effective", p.EffectiveRate, "6.17")
	if !p.Rows[1].Due.Equal(d("2026-02-28")) || !p.DebtFreeOn.Equal(d("2027-12-31")) {
		t.Errorf("due days %v %v", p.Rows[1].Due, p.DebtFreeOn)
	}
}

func TestImpliedRate(t *testing.T) {
	// 0 % Finanzierung: 10 × 99.90 for 999 — no interest.
	p := BuildPlan(Liability{Principal: m("999"), InstallmentAmount: mp("99.90"), Installments: 10, FirstDue: d("2026-01-01")})
	eq(t, "zero", p.EffectiveRate, "0")
	eq(t, "interest", p.TotalInterest, "0")
	// 12 × 88.85 for 1000 is about 12.7 % effective.
	p = BuildPlan(Liability{Principal: m("1000"), InstallmentAmount: mp("88.85"), Installments: 12, FirstDue: d("2026-01-01")})
	if p.EffectiveRate.LessThan(m("12.5")) || p.EffectiveRate.GreaterThan(m("12.9")) {
		t.Errorf("effective %s", p.EffectiveRate)
	}
	if !p.Rows[len(p.Rows)-1].Balance.IsZero() || p.Rows[len(p.Rows)-1].Payment.Sub(m("88.85")).Abs().GreaterThan(m("0.10")) {
		t.Errorf("last row %+v", p.Rows[len(p.Rows)-1])
	}
}

func TestAssetDepreciation(t *testing.T) {
	a := Asset{Name: "Golf", Kind: AssetCar, Linear: true, PurchasePrice: mp("24000"), AcquiredOn: dp("2024-01-15"),
		DepreciationYrs: 8, ResidualValue: m("4000"), Value: m("1")}
	for _, c := range []struct {
		on   string
		want string
		held bool
	}{
		{"2024-01-14", "0", false},
		{"2024-01-15", "24000", true},
		{"2026-01-15", "19000", true},
		{"2026-01-14", "19208.33", true},
		{"2040-01-01", "4000", true},
	} {
		v, held := AssetValueOn(a, d(c.on))
		if held != c.held {
			t.Errorf("%s held %v", c.on, held)
		}
		eq(t, c.on, v, c.want)
	}
	a.DisposedOn = dp("2026-06-01")
	if _, held := AssetValueOn(a, d("2026-06-01")); held {
		t.Error("held after it was sold")
	}
	k := Asset{Kind: AssetDeposit, Value: m("2400")}
	if v, held := AssetValueOn(k, d("2020-01-01")); !held || !v.Equal(m("2400")) {
		t.Error("a deposit without a day counts always")
	}
}

func TestSplitToTheCent(t *testing.T) {
	a, b := uuid.MustParse("00000000-0000-0000-0000-00000000000a"), uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	members := []Member{{ID: b}, {ID: a}}
	def := DefaultShares(members)
	if len(def) != 2 || !def[0].Pct.Equal(m("50")) || def[0].UserID != a {
		t.Fatalf("default %+v", def)
	}
	for _, v := range []string{"1000.01", "-0.01", "0", "33.33", "-1234.57", "0.03"} {
		for _, sh := range [][]Share{def, {{a, m("33.33")}, {b, m("66.67")}}, {{a, m("100")}, {b, m("0")}}} {
			parts := Split(m(v), sh)
			eq(t, "sum "+v, parts[a].Add(parts[b]), v)
		}
	}
	parts := Split(m("1000.01"), def)
	eq(t, "a", parts[a], "500.01")
	eq(t, "b", parts[b], "500.00")
	parts = Split(m("10"), []Share{{a, m("100")}, {b, m("0")}})
	eq(t, "zero share", parts[b], "0")
	if validateShares([]Share{{a, m("60")}, {b, m("30")}}, members) == nil {
		t.Error("90 % accepted")
	}
	if validateShares([]Share{{a, m("60")}}, members) == nil {
		t.Error("a missing member accepted")
	}
	if validateShares([]Share{{a, m("60.001")}, {b, m("39.999")}}, members) == nil {
		t.Error("three decimals accepted")
	}
	if err := validateShares([]Share{{a, m("70")}, {b, m("30")}}, members); err != nil {
		t.Error(err)
	}
}

// TestEvaluateReconciles is the acceptance fixture: the views add up to the cent — mine + the
// spouse's part of household items = the household items; the spouse's private account is never in
// mine or in the household view; an opted-in private account counts in the household view.
func TestEvaluateReconciles(t *testing.T) {
	a, b := uuid.MustParse("00000000-0000-0000-0000-00000000000a"), uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	members := []Member{{ID: a, Me: true}, {ID: b}}
	joint, mine, tagesgeld, amex, spouse := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	balAt := d("2026-11-20")
	accs := []finport.AccountBalance{
		{ID: joint, OwnerID: a, Name: "Gemeinschaftskonto", Kind: "checking", Shared: true, Balance: mp("2000.01"), BalanceAt: &balAt},
		{ID: mine, OwnerID: a, Name: "Girokonto", Kind: "checking", Balance: mp("1500.00"), BalanceAt: &balAt},
		{ID: tagesgeld, OwnerID: a, Name: "Tagesgeld", Kind: "savings", Balance: mp("10000.00"), BalanceAt: &balAt},
		{ID: amex, OwnerID: a, Name: "Amex", Kind: "card", Balance: mp("-321.45"), BalanceAt: &balAt},
		// The spouse's private account: RLS would hide it; the evaluation must ignore it anyway.
		{ID: spouse, OwnerID: b, Name: "Spouse private", Kind: "checking", Balance: mp("99999.99"), BalanceAt: &balAt},
		{ID: uuid.New(), OwnerID: a, Name: "No balance", Kind: "checking"},
	}
	bk := []finport.Booking{
		{ID: uuid.New(), AccountID: joint, BookingDate: d("2026-11-10"), Amount: m("-100.00")},
		{ID: uuid.New(), AccountID: joint, BookingDate: d("2026-11-21"), Amount: m("50.00")}, // after the balance day
		{ID: uuid.New(), AccountID: joint, BookingDate: d("2026-11-05"), Amount: m("-40.00"), CategoryKey: duplicateCategory},
	}
	broker := uuid.New()
	days := []time.Time{d("2026-10-31"), d("2026-11-21")}
	vals := []investport.Valuation{
		{AccountID: broker, OwnerID: a, Visibility: scope.Private, Broker: "IBKR", Label: "Depot", Day: days[0], Securities: m("5000"), Cash: m("0")},
		{AccountID: broker, OwnerID: a, Visibility: scope.Private, Broker: "IBKR", Label: "Depot", Day: days[1], Securities: m("5100.50"), Cash: m("0")},
	}
	car := Asset{ID: uuid.New(), OwnerID: a, Shared: true, Kind: AssetCar, Name: "Car", Value: m("12000.01")}
	klarna := Liability{ID: uuid.New(), OwnerID: a, Kind: LiabilityInstallment, Name: "Sofa", Principal: m("999"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-10-15")}
	kaution := Claim{ID: uuid.New(), OwnerID: a, Shared: true, Kind: "deposit", Name: "Kaution", Amount: m("2400"), Since: dp("2025-01-01")}
	in := Inputs{Viewer: a, Members: members, Days: days, Accounts: accs, Bookings: bk, Valuations: vals,
		Assets: []Asset{car}, Liabilities: []Liability{klarna}, Claims: []Claim{kaution},
		OptIn: map[ItemKey]bool{{ItemBank, tagesgeld}: true}}
	res := Evaluate(in)
	if res.Excluded != 1 || len(res.ExcludedNames) != 1 || res.ExcludedNames[0] == "" {
		t.Errorf("excluded %d %q", res.Excluded, res.ExcludedNames)
	}
	now := res.Points[1]
	// Joint: 2000.01 + 50.00 booked after the balance day = 2050.01 today; 2100.01 at the end of October.
	eq(t, "shared cash", now.Shared.Cash, "2050.01")
	eq(t, "shared cash october", res.Points[0].Shared.Cash, "2100.01")
	eq(t, "shared assets", now.Shared.Assets, "12000.01")
	eq(t, "shared receivables", now.Shared.Receivables, "2400")
	eq(t, "shared net", now.Shared.Net(), "16450.02")
	// Mine: private 1500 + 10000 + 5100.50 − 321.45 − (999 − 333 − 333 paid on schedule by 21.11.) + half of the shared.
	eq(t, "mine cash", now.Mine.Cash, "2525.01")
	eq(t, "mine savings", now.Mine.Savings, "10000")
	eq(t, "mine broker", now.Mine.Broker, "5100.50")
	eq(t, "mine liabilities", now.Mine.Liabilities, "654.45")
	eq(t, "mine assets", now.Mine.Assets, "6000.01")
	eq(t, "mine receivables", now.Mine.Receivables, "1200")
	eq(t, "mine net", now.Mine.Net(), "24171.07")
	// The spouse's part of household items + mine = all household items, to the cent.
	eq(t, "members", now.MemberShared[a].Add(now.MemberShared[b]), "16450.02")
	eq(t, "member b", now.MemberShared[b], "8225.00")
	// Only the opted-in Tagesgeld reaches the household view.
	eq(t, "opt-in", now.OptIn.Net(), "10000")
	for _, it := range res.Items {
		if it.Key.ID == spouse {
			t.Fatal("the spouse's private account became an item")
		}
	}
	// A liability an account carries is shown, not counted.
	klarna.AccountID = &amex
	in.Liabilities = []Liability{klarna}
	eq(t, "covered", Evaluate(in).Points[1].Mine.Liabilities, "321.45")
}

func TestSuggestPlans(t *testing.T) {
	acc := uuid.New()
	kAcc := uuid.New()
	bk := []finport.Booking{
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-09-01"), Amount: m("-49.99"), Name: "Klarna", Purpose: "Ratenkauf 4711"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-01"), Amount: m("-49.99"), Name: "Klarna", Purpose: "Ratenkauf 4711"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-11-01"), Amount: m("-49.99"), Name: "Klarna", Purpose: "Ratenkauf 4711"},
		// Ordinary Klarna purchases are no plan.
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-03"), Amount: m("-20.00"), Name: "Klarna", Purpose: "Zalando"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-11-03"), Amount: m("-20.00"), Name: "Klarna", Purpose: "Zalando"},
		// A loan rate by creditor id.
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-10-30"), Amount: m("-310.00"), Name: "Santander", Purpose: "Kreditrate",
			CreditorID: "DE11ZZZ00000012345"},
		{ID: uuid.New(), AccountID: acc, BookingDate: d("2026-11-30"), Amount: m("-310.00"), Name: "Santander", Purpose: "Kreditrate",
			CreditorID: "DE11ZZZ00000012345"},
	}
	accs := []finport.AccountBalance{{ID: kAcc, Kind: "bnpl", Name: "Klarna"}}
	got := SuggestPlans(bk, nil, accs, d("2026-11-21"))
	if len(got) != 1 || got[0].Creditor != "Klarna" || got[0].Paid != 3 || !got[0].Installment.Equal(m("49.99")) ||
		got[0].CoveredBy == nil || *got[0].CoveredBy != kAcc {
		t.Fatalf("suggestions %+v", got)
	}
	got = SuggestPlans(bk, nil, nil, d("2026-12-05"))
	if len(got) != 2 || got[0].MatchText != "de11zzz00000012345" || got[0].Paid != 2 {
		t.Fatalf("loan suggestion %+v", got)
	}
	// Once a liability names it, no suggestion.
	l := Liability{ID: uuid.New(), MatchText: "Klarna", Principal: m("149.97"), Installments: 3, AnnualRate: mp("0"), FirstDue: d("2026-09-01")}
	if got := SuggestPlans(bk, []Liability{l}, nil, d("2026-11-21")); len(got) != 0 {
		t.Fatalf("still suggested %+v", got)
	}
}

func TestTermTasks(t *testing.T) {
	acc := uuid.New()
	term := SavingsTerm{ID: uuid.New(), AccountID: acc, Rate: m("3.5"), PromoUntil: dp("2027-01-31"), FollowRate: mp("1.25"),
		MaturesOn: dp("2026-12-01"), Shared: true}
	got := termTasks(term, "Trade Republic", "ru", d("2026-11-21"))
	if len(got) != 2 {
		t.Fatalf("tasks %+v", got)
	}
	if !got[0].Due.Equal(d("2027-01-10")) || got[0].DedupeKey != "networth.promo:"+acc.String()+":2027-01-31:household" ||
		got[0].Visibility != scope.Household {
		t.Errorf("promo task %+v", got[0])
	}
	// The maturity is 10 days off: due today.
	if !got[1].Due.Equal(d("2026-11-21")) || got[1].DedupeKey != "networth.matures:"+acc.String()+":2026-12-01:household" {
		t.Errorf("maturity task %+v", got[1])
	}
	if got := termTasks(term, "", "en", d("2027-02-01")); len(got) != 0 {
		t.Errorf("past dates: %+v", got)
	}
}

func TestMonthDays(t *testing.T) {
	got := MonthDays(d("2025-12-15"), d("2026-02-10"))
	if len(got) != 3 || !got[0].Equal(d("2025-12-31")) || !got[2].Equal(d("2026-02-10")) {
		t.Fatalf("%v", got)
	}
}

// A broker account whose cash is not known counts its securities only and is marked so (the page
// shows «без наличных на счёте»); it is not an estimate for that alone.
func TestEvaluateBrokerCashUnknown(t *testing.T) {
	a := uuid.New()
	tr := uuid.New()
	days := []time.Time{d("2026-11-21")}
	in := Inputs{Viewer: a, Members: []Member{{ID: a}}, Days: days, Valuations: []investport.Valuation{
		{AccountID: tr, OwnerID: a, Visibility: scope.Private, Broker: "trade_republic", Label: "TR", Day: days[0],
			Securities: m("22000"), CashUnknown: true}}}
	res := Evaluate(in)
	eq(t, "broker", res.Points[0].Mine.Broker, "22000")
	if len(res.Items) != 1 || !res.Items[0].CashUnknown || res.Items[0].Estimated {
		t.Fatalf("items %+v", res.Items)
	}
	if got := itemToAPI(ItemView{Item: res.Items[0], Value: res.Items[0].Values[0], Class: ClassBroker}); got.CashUnknown == nil ||
		!*got.CashUnknown {
		t.Errorf("api %+v", got)
	}
}
