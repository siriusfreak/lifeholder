package subscriptions

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

func ptrDec(s string) *decimal.Decimal { x := dec(s); return &x }
func ptrDay(s string) *time.Time       { x := d(s); return &x }

func member(name, kind, value, joined string) PoolMember {
	m := PoolMember{ID: uuid.New(), Name: name, ShareKind: kind, JoinedOn: d(joined)}
	if value != "" {
		m.ShareValue = ptrDec(value)
	}
	return m
}

// monthlyCharges makes n monthly charges of amount from start.
func monthlyCharges(start string, n int, amount string) []Charge {
	out := make([]Charge, n)
	for i := range n {
		out[i] = Charge{ID: uuid.New(), Source: "bank", ChargedOn: addMonths(d(start), i), Amount: dec(amount), Currency: "EUR"}
	}
	return out
}

func spotify(amount string) Subscription {
	return Subscription{ID: uuid.New(), Name: "Spotify", Merchant: "Spotify", Amount: dec(amount), Currency: "EUR", Cadence: Monthly}
}

func TestSplitChargeEqualFixedPercent(t *testing.T) {
	anna, boris := member("Аня", ShareEqual, "", "2026-01-01"), member("Борис", ShareEqual, "", "2026-01-01")
	dues, owner := splitCharge(dec("17.99"), []PoolMember{anna, boris})
	if !dues[anna.ID].Equal(dec("6.00")) || !dues[boris.ID].Equal(dec("6.00")) || !owner.Equal(dec("5.99")) {
		t.Errorf("equal: %v %v owner %v", dues[anna.ID], dues[boris.ID], owner)
	}
	fixed, pct, eq := member("Витя", ShareFixed, "5", "2026-01-01"), member("Галя", SharePercent, "30", "2026-01-01"),
		member("Даша", ShareEqual, "", "2026-01-01")
	dues, owner = splitCharge(dec("20.00"), []PoolMember{fixed, pct, eq})
	// 20 − 5 fixed − 6 (30 %) = 9 left, split between Даша and the owner.
	if !dues[fixed.ID].Equal(dec("5")) || !dues[pct.ID].Equal(dec("6")) || !dues[eq.ID].Equal(dec("4.5")) || !owner.Equal(dec("4.5")) {
		t.Errorf("mixed: %v %v %v owner %v", dues[fixed.ID], dues[pct.ID], dues[eq.ID], owner)
	}
	// Fixed shares above the price leave the owner below zero, never the equal shares.
	big := member("Е", ShareFixed, "25", "2026-01-01")
	dues, owner = splitCharge(dec("20.00"), []PoolMember{big, eq})
	if !dues[eq.ID].IsZero() || !owner.Equal(dec("-5")) {
		t.Errorf("over: %v owner %v", dues[eq.ID], owner)
	}
}

func TestComputePoolDuesJoinLeavePriceChange(t *testing.T) {
	sub := spotify("19.99")
	// 17.99 for Jan–Mar, then 19.99 from April (the price went up).
	charges := append(monthlyCharges("2026-01-05", 3, "17.99"), monthlyCharges("2026-04-05", 3, "19.99")...)
	anna := member("Аня", ShareEqual, "", "2026-01-01")
	boris := member("Борис", ShareEqual, "", "2026-03-01") // joins for March
	boris.LeftOn = ptrDay("2026-04-30")                    // and leaves after April
	st := computePool(sub, charges, []PoolMember{anna, boris}, nil, d("2026-06-20"))
	if len(st.Charges) != 6 {
		t.Fatalf("charges %d", len(st.Charges))
	}
	a, b := st.Members[0], st.Members[1]
	// Аня: Jan, Feb 17.99/2 = 9.00 (owner 8.99); Mar 17.99/3 = 6.00; Apr 19.99/3 = 6.66; May, Jun 19.99/2 = 10.00.
	if !a.Due.Equal(dec("50.66")) {
		t.Errorf("Аня due %v", a.Due)
	}
	if !b.Due.Equal(dec("12.66")) || b.SharePerPeriod.IsPositive() {
		t.Errorf("Борис due %v share %v", b.Due, b.SharePerPeriod)
	}
	if !a.SharePerPeriod.Equal(dec("10.00")) || !st.OwnerShare.Equal(dec("9.99")) {
		t.Errorf("shares %v owner %v", a.SharePerPeriod, st.OwnerShare)
	}
	if !st.Charged.Equal(dec("113.94")) || !st.OwnerDue.Add(a.Due).Add(b.Due).Equal(st.Charged) {
		t.Errorf("charged %v owner %v", st.Charged, st.OwnerDue)
	}
	if !st.OwedToMe.Equal(dec("63.32")) || a.PeriodsBehind != 6 || a.PaidUntil != nil || !a.FirstUnpaid.Equal(d("2026-01-05")) {
		t.Errorf("owed %v behind %d until %v", st.OwedToMe, a.PeriodsBehind, a.PaidUntil)
	}
	// Charges before the first join are not shared.
	late := member("Аня", ShareEqual, "", "2026-05-01")
	st = computePool(sub, charges, []PoolMember{late}, nil, d("2026-06-20"))
	if len(st.Charges) != 2 || !st.Members[0].Due.Equal(dec("20.00")) {
		t.Errorf("late join: %d %v", len(st.Charges), st.Members[0].Due)
	}
}

func TestComputePoolFixedShareOwnerCoversRest(t *testing.T) {
	sub := spotify("17.99")
	charges := monthlyCharges("2026-01-05", 4, "17.99")
	anna := member("Аня", ShareFixed, "5", "2026-01-01")
	st := computePool(sub, charges, []PoolMember{anna}, nil, d("2026-04-20"))
	if !st.Members[0].Due.Equal(dec("20")) || !st.OwnerDue.Equal(dec("51.96")) || !st.OwnerShare.Equal(dec("12.99")) {
		t.Errorf("fixed: %v owner %v share %v", st.Members[0].Due, st.OwnerDue, st.OwnerShare)
	}
}

func TestComputePoolPaymentsCoverage(t *testing.T) {
	sub := spotify("18.00")
	next := d("2026-05-05")
	sub.NextCharge = &next
	charges := monthlyCharges("2026-01-05", 4, "18.00") // Jan–Apr, 9.00 each for Аня
	anna := member("Аня", ShareEqual, "", "2026-01-01")
	mid := anna.ID
	pay := func(on, amount, kind, dir string) PoolPayment {
		return PoolPayment{ID: uuid.New(), MemberID: &mid, Kind: kind, Direction: dir, PaidOn: d(on), Amount: dec(amount)}
	}
	// Paid two months: covered until the day before the March charge.
	st := computePool(sub, charges, []PoolMember{anna}, []PoolPayment{pay("2026-01-10", "18.00", PayBank, DirIn)}, d("2026-04-20"))
	a := st.Members[0]
	if !a.Owes.Equal(dec("18")) || a.PeriodsBehind != 2 || !a.PaidUntil.Equal(d("2026-03-04")) || !a.LastPaidOn.Equal(d("2026-01-10")) {
		t.Errorf("two months: owes %v behind %d until %v", a.Owes, a.PeriodsBehind, a.PaidUntil)
	}
	// Paid a year at once: all four charges and 8 periods ahead → until the day before the 13th.
	st = computePool(sub, charges, []PoolMember{anna}, []PoolPayment{pay("2026-01-10", "108.00", PayBank, DirIn)}, d("2026-04-20"))
	a = st.Members[0]
	if !a.Owes.Equal(dec("-72")) || a.PeriodsAhead != 8 || !a.PaidUntil.Equal(d("2027-01-04")) || a.PeriodsBehind != 0 {
		t.Errorf("year: owes %v ahead %d until %v", a.Owes, a.PeriodsAhead, a.PaidUntil)
	}
	// Cash in and out; rejected credits do not count.
	rej := pay("2026-02-10", "50.00", PayBank, DirIn)
	rej.Rejected = true
	st = computePool(sub, charges, []PoolMember{anna}, []PoolPayment{pay("2026-01-10", "40.00", PayCash, DirIn),
		pay("2026-01-11", "4.00", PayCash, DirOut), rej}, d("2026-04-20"))
	a = st.Members[0]
	if !a.Paid.Equal(dec("36")) || !a.Owes.IsZero() || !a.PaidUntil.Equal(d("2026-05-04")) || !st.Collected.Equal(dec("36")) {
		t.Errorf("cash: paid %v owes %v until %v collected %v", a.Paid, a.Owes, a.PaidUntil, st.Collected)
	}
}

func TestComputePoolProviderCharge(t *testing.T) {
	sub := spotify("18.00")
	charges := monthlyCharges("2026-01-05", 2, "18.00")
	anna := member("Аня", ShareEqual, "", "2026-01-01")
	mid := anna.ID
	// Аня paid the March charge herself: it is a charge of the pool and her payment.
	prov := PoolPayment{ID: uuid.New(), MemberID: &mid, Kind: PayProvider, Direction: DirIn, PaidOn: d("2026-03-05"), Amount: dec("18.00")}
	st := computePool(sub, charges, []PoolMember{anna}, []PoolPayment{prov}, d("2026-03-20"))
	a := st.Members[0]
	if len(st.Charges) != 3 || !a.Due.Equal(dec("27")) || !a.Paid.Equal(dec("18")) || !a.Owes.Equal(dec("9")) || !st.Collected.IsZero() {
		t.Errorf("provider: %d due %v paid %v owes %v", len(st.Charges), a.Due, a.Paid, a.Owes)
	}
	if c := st.Charges[2]; c.PaidBy == nil || *c.PaidBy != mid || c.Source != PayProvider {
		t.Errorf("provider charge %+v", c)
	}
}

func credit(name, iban, purpose, amount, on string) finport.Booking {
	return finport.Booking{ID: uuid.New(), Name: name, CounterpartyIBAN: iban, Purpose: purpose, Amount: dec(amount), Currency: "EUR",
		BookingDate: d(on)}
}

func poolOf(sub Subscription, members ...PoolMember) poolCtx {
	st := computePool(sub, monthlyCharges("2026-01-05", 6, sub.Amount.String()), members, nil, d("2026-06-20"))
	return poolCtx{Sub: sub, Currency: st.Currency, Members: st.Members, Rejected: map[uuid.UUID]bool{}}
}

func TestMatchPoolsEvidence(t *testing.T) {
	sub := spotify("18.00")
	anna := member("Anna Schäfer", ShareEqual, "", "2026-01-01")
	anna.IBANs = []string{"DE89370400440532013000"}
	p := poolOf(sub, anna)
	byIBAN := credit("A. Schaefer", "DE89 3704 0044 0532 0130 00", "Danke", "9.00", "2026-03-01")         // IBAN + one share
	byIBANOdd := credit("A. Schaefer", "DE89370400440532013000", "Danke", "13.50", "2026-03-02")          // IBAN, no fit, no words
	byIBANQuarter := credit("A. Schaefer", "DE89370400440532013000", "Spotify Q2", "27.00", "2026-04-01") // IBAN + 3 shares + word
	// IBAN alone is not enough for several shares: a round transfer from a friend may be dinner or a gift.
	var dinners []finport.Booking
	for i, x := range []struct{ purpose, amount string }{{"Pizza", "18.00"}, {"Kino", "27.00"}, {"Geburtstag", "36.00"},
		{"", "45.00"}, {"Danke", "54.00"}} {
		dinners = append(dinners, credit("A. Schaefer", "DE89370400440532013000", x.purpose, x.amount, "2026-03-1"+string(rune('0'+i))))
	}
	byName := credit("ANNA SCHAEFER", "DE02120300000000202051", "Spotify Februar", "9.00", "2026-02-10") // name + subscription word
	byNameGeneric := credit("Anna Schaefer", "", "Abo Anteil", "12.34", "2026-02-11")                    // name + «Abo»
	nameOnly := credit("Anna Schäfer", "", "Pizza", "9.00", "2026-02-12")                                // name alone
	transfer := credit("Anna Schäfer", "DE89370400440532013000", "Spotify", "9.00", "2026-02-13")        // own transfer
	transfer.IsTransfer = true
	early := credit("Anna Schäfer", "DE89370400440532013000", "Spotify", "9.00", "2025-11-01") // before joining
	takenB := credit("Anna Schäfer", "DE89370400440532013000", "Spotify", "9.00", "2026-02-14")
	all := append([]finport.Booking{byIBAN, byIBANOdd, byIBANQuarter, byName, byNameGeneric, nameOnly, transfer, early, takenB}, dinners...)
	hits := matchPools([]poolCtx{p}, all, map[uuid.UUID]bool{takenB.ID: true})
	for _, b := range []finport.Booking{byIBAN, byIBANQuarter, byName, byNameGeneric} {
		if h, ok := hits[b.ID]; !ok || h.MemberID != anna.ID {
			t.Errorf("%s / %s not matched: %+v", b.Name, b.Purpose, h)
		}
	}
	for _, b := range append([]finport.Booking{byIBANOdd, nameOnly, transfer, early, takenB}, dinners...) {
		if _, ok := hits[b.ID]; ok {
			t.Errorf("%s / %s %s matched", b.Name, b.Purpose, b.Amount)
		}
	}
	// Rejected for the pool: never again.
	p.Rejected[byIBAN.ID] = true
	if _, ok := matchPools([]poolCtx{p}, []finport.Booking{byIBAN}, nil)[byIBAN.ID]; ok {
		t.Error("a rejected credit matched")
	}
}

func TestMatchPoolsAmbiguous(t *testing.T) {
	// The same friend shares Spotify and Netflix at the same price: «Abo» does not say which.
	anna := member("Anna Schäfer", ShareEqual, "", "2026-01-01")
	anna.IBANs = []string{"DE89370400440532013000"}
	anna2 := anna
	anna2.ID = uuid.New()
	sp, nf := spotify("18.00"), spotify("18.00")
	nf.Name, nf.Merchant = "Netflix", "Netflix"
	pools := []poolCtx{poolOf(sp, anna), poolOf(nf, anna2)}
	generic := credit("Anna Schäfer", "DE89370400440532013000", "Abo", "9.00", "2026-03-01")
	named := credit("Anna Schäfer", "DE89370400440532013000", "Netflix März", "9.00", "2026-03-02")
	hits := matchPools(pools, []finport.Booking{generic, named}, nil)
	if _, ok := hits[generic.ID]; ok {
		t.Error("an ambiguous credit was matched")
	}
	if h, ok := hits[named.ID]; !ok || h.SubID != nf.ID {
		t.Errorf("the named credit: %+v", h)
	}
	cs := poolCandidates(pools[0], pools, []finport.Booking{generic, named}, map[uuid.UUID]bool{named.ID: true}, false)
	if len(cs) != 1 || cs[0].Booking.ID != generic.ID || !cs[0].Ambiguous || cs[0].MemberID == nil || *cs[0].MemberID != anna.ID {
		t.Errorf("candidates: %+v", cs)
	}
	// Two friends with one surname in one pool: their shared word alone does not decide.
	m1, m2 := member("Anna Weber", ShareEqual, "", "2026-01-01"), member("Boris Weber", ShareEqual, "", "2026-01-01")
	p := poolOf(sp, m1, m2)
	weber := credit("Weber", "", "Spotify", "6.00", "2026-03-03")
	if _, ok := matchPools([]poolCtx{p}, []finport.Booking{weber}, nil)[weber.ID]; ok {
		t.Error("a surname both share was matched")
	}
	anna3 := credit("Anna Weber", "", "Spotify", "6.00", "2026-03-03")
	if h, ok := matchPools([]poolCtx{p}, []finport.Booking{anna3}, nil)[anna3.ID]; !ok || h.MemberID != m1.ID {
		t.Errorf("Anna Weber: %+v", h)
	}
}

func TestPoolCandidatesAll(t *testing.T) {
	sub := spotify("18.00")
	anna := member("Аня", ShareEqual, "", "2026-01-01")
	p := poolOf(sub, anna)
	salary := credit("Arbeitgeber GmbH", "", "Gehalt", "3000.00", "2026-03-01")
	old := credit("Someone", "", "x", "5.00", "2025-10-01")
	if cs := poolCandidates(p, nil, []finport.Booking{salary}, nil, false); len(cs) != 0 {
		t.Errorf("no evidence listed: %+v", cs)
	}
	cs := poolCandidates(p, nil, []finport.Booking{salary, old}, nil, true)
	if len(cs) != 1 || cs[0].Booking.ID != salary.ID || cs[0].MemberID != nil {
		t.Errorf("all: %+v", cs)
	}
}

func TestPoolWords(t *testing.T) {
	if !poolShares("Anna Schäfer", "ANNA SCHAEFER") || !poolShares("Zoë", "ZOE") || poolShares("Spotify Premium Family", "Premium Family") ||
		!poolGeneric("Anteil Подписка") || poolGeneric("Abonnentin") || poolShares("", "x") {
		t.Error("pool words")
	}
	if !wholeShares(dec("27.00"), dec("9.00")) || !wholeShares(dec("8.99"), dec("9.00")) || wholeShares(dec("13.50"), dec("9.00")) ||
		wholeShares(dec("9"), decimal.Zero) {
		t.Error("whole shares")
	}
}

// Percentages adding up to 100 never bill more than the charge: the cents left go to the largest
// remainders, the owner is never below zero.
func TestSplitChargePercentRounding(t *testing.T) {
	a, b := member("Аня", SharePercent, "50", "2026-01-01"), member("Борис", SharePercent, "50", "2026-01-01")
	dues, owner := splitCharge(dec("17.99"), []PoolMember{a, b})
	if sum := dues[a.ID].Add(dues[b.ID]); !sum.Equal(dec("17.99")) || !owner.IsZero() {
		t.Errorf("50/50 of 17.99: %v + %v, owner %v", dues[a.ID], dues[b.ID], owner)
	}
	x, y, z := member("X", SharePercent, "33.33", "2026-01-01"), member("Y", SharePercent, "33.33", "2026-01-01"),
		member("Z", SharePercent, "33.34", "2026-01-01")
	dues, owner = splitCharge(dec("17.99"), []PoolMember{x, y, z})
	if sum := dues[x.ID].Add(dues[y.ID]).Add(dues[z.ID]); !sum.Equal(dec("17.99")) || owner.IsNegative() {
		t.Errorf("thirds of 17.99: %v %v %v, owner %v", dues[x.ID], dues[y.ID], dues[z.ID], owner)
	}
	// 30 % of 9.99 is 2.997: 3.00 for one, the owner keeps the rest.
	p := member("P", SharePercent, "30", "2026-01-01")
	if dues, owner = splitCharge(dec("9.99"), []PoolMember{p}); !dues[p.ID].Equal(dec("3")) || !owner.Equal(dec("6.99")) {
		t.Errorf("30 %%: %v owner %v", dues[p.ID], owner)
	}
	// Equal parts that would round up past what is left are cut instead: 0.05 between 3 → 0.02 each
	// would leave the owner 0.01; 0.02 between 3 must not give 0.01 × 2 + owner 0.00 below zero.
	e1, e2 := member("E1", ShareEqual, "", "2026-01-01"), member("E2", ShareEqual, "", "2026-01-01")
	for _, amount := range []string{"0.02", "0.05", "0.10", "17.99", "20.00"} {
		dues, owner = splitCharge(dec(amount), []PoolMember{e1, e2})
		if owner.IsNegative() || !dues[e1.ID].Add(dues[e2.ID]).Add(owner).Equal(dec(amount)) {
			t.Errorf("equal %s: %v %v owner %v", amount, dues[e1.ID], dues[e2.ID], owner)
		}
	}
	// A year of 50/50 on 17.99 bills the participants exactly the charges.
	sub := spotify("17.99")
	st := computePool(sub, monthlyCharges("2026-01-05", 12, "17.99"), []PoolMember{a, b}, nil, d("2026-12-20"))
	if due := st.Members[0].Due.Add(st.Members[1].Due); !due.Equal(dec("215.88")) || st.OwnerDue.IsNegative() || st.OwnerShare.IsNegative() {
		t.Errorf("a year: participants %v, owner %v / %v", due, st.OwnerDue, st.OwnerShare)
	}
}

// A manual subscription in USD the detection attached euro debits to counts in euros: the charges,
// the shares and the credits.
func TestComputePoolChargesInAnotherCurrency(t *testing.T) {
	sub := spotify("20.00")
	sub.Name, sub.Merchant, sub.Currency = "ChatGPT Plus", "OpenAI", "USD"
	anna := member("Anna Schäfer", ShareEqual, "", "2026-01-01")
	anna.IBANs = []string{"DE89370400440532013000"}
	st := computePool(sub, monthlyCharges("2026-01-05", 3, "18.60"), []PoolMember{anna}, nil, d("2026-03-20"))
	if st.Currency != "EUR" || !st.Price.Equal(dec("18.60")) || len(st.Charges) != 3 || !st.Members[0].Due.Equal(dec("27.90")) ||
		!st.Members[0].SharePerPeriod.Equal(dec("9.30")) || !st.OwnerShare.Equal(dec("9.30")) {
		t.Fatalf("pool %s %v: %d charges, due %v, share %v", st.Currency, st.Price, len(st.Charges), st.Members[0].Due,
			st.Members[0].SharePerPeriod)
	}
	p := poolCtx{Sub: sub, Currency: st.Currency, Members: st.Members, Rejected: map[uuid.UUID]bool{}}
	c := credit("A. Schaefer", "DE89370400440532013000", "Danke", "9.30", "2026-02-10")
	if h, ok := matchPools([]poolCtx{p}, []finport.Booking{c}, nil)[c.ID]; !ok || h.MemberID != anna.ID {
		t.Errorf("a euro credit for the USD subscription: %+v", h)
	}
	// Without charges the subscription's own currency and price hold.
	if cur, price := poolTerms(sub, nil); cur != "USD" || !price.Equal(dec("20")) {
		t.Errorf("no charges: %s %v", cur, price)
	}
}

// A changed share applies from its day on: earlier charges keep the split they had.
func TestComputePoolShareHistory(t *testing.T) {
	anna := member("Аня", ShareEqual, "", "2026-01-01")
	// Equal until March, fixed 3.00 from April.
	anna.ShareHistory = anna.shareChange(d("2026-04-01"))
	anna.ShareKind, anna.ShareValue = ShareFixed, ptrDec("3")
	if len(anna.ShareHistory) != 1 || !anna.ShareHistory[0].Until.Equal(d("2026-03-31")) || anna.ShareHistory[0].Kind != ShareEqual {
		t.Fatalf("history %+v", anna.ShareHistory)
	}
	st := computePool(spotify("18.00"), monthlyCharges("2026-01-05", 6, "18.00"), []PoolMember{anna}, nil, d("2026-06-20"))
	if m := st.Members[0]; !m.Due.Equal(dec("36")) || !m.SharePerPeriod.Equal(dec("3")) || !st.OwnerDue.Equal(dec("72")) {
		t.Errorf("due %v share %v owner %v", m.Due, m.SharePerPeriod, st.OwnerDue)
	}
	// A later change from mid-February replaces what came after it; one from June keeps both.
	h := anna.shareChange(d("2026-02-15"))
	if len(h) != 1 || !h[0].Until.Equal(d("2026-02-14")) || h[0].Kind != ShareEqual {
		t.Errorf("from February %+v", h)
	}
	h = anna.shareChange(d("2026-06-01"))
	if len(h) != 2 || !h[1].Until.Equal(d("2026-05-31")) || h[1].Kind != ShareFixed || !h[1].Value.Equal(dec("3")) {
		t.Errorf("from June %+v", h)
	}
	// From the join day: a correction of every charge.
	if h = anna.shareChange(d("2026-01-01")); h != nil {
		t.Errorf("from the join %+v", h)
	}
	if raw, err := encodeShareHistory(anna.ShareHistory); err != nil {
		t.Fatal(err)
	} else if back, err := decodeShareHistory([]byte(raw)); err != nil || len(back) != 1 || !back[0].Until.Equal(d("2026-03-31")) ||
		back[0].Value != nil {
		t.Errorf("round trip %s → %+v %v", raw, back, err)
	}
}
