package budget

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func out(owner, account uuid.UUID, shared bool, day, amount, cat string) finport.Outflow {
	return finport.Outflow{ID: uuid.New(), OwnerID: owner, AccountID: account, Shared: shared, BookingDate: at(day),
		Amount: dec(amount), Currency: "EUR", CategoryKey: cat}
}

func TestSpendsFilterAndStories(t *testing.T) {
	me, acc := uuid.New(), uuid.New()
	purchase := out(me, acc, false, "2026-11-02", "-100", "shopping.clothing")
	refund := out(me, acc, false, "2026-11-10", "40", "income.reimbursement")
	refund.StoryNet, refund.StoryAnchor = finport.StoryNetPurchase, purchase.ID
	loan := out(me, acc, false, "2026-11-03", "-50", "other.misc")
	loan.StoryNet = finport.StoryNetNone
	transfer := out(me, acc, false, "2026-11-04", "-500", "transfers.internal")
	transfer.IsTransfer = true
	salary := out(me, acc, false, "2026-11-27", "3000", "income.salary")
	usd := out(me, acc, false, "2026-11-05", "-10", "dining")
	usd.Currency = "USD"
	pending := out(me, acc, false, "2026-11-06", "-7", "")
	// The refund's purchase is outside the range: given as an anchor only.
	old := out(me, acc, false, "2026-09-01", "-80", "travel.flights")
	late := out(me, acc, false, "2026-11-12", "80", "income.refunds")
	late.StoryNet, late.StoryAnchor = finport.StoryNetPurchase, old.ID

	rows := spends([]finport.Outflow{purchase, refund, loan, transfer, salary, usd, pending, late}, []finport.Outflow{old}, fxport.Table{})
	got := map[string]decimal.Decimal{}
	for _, r := range rows {
		got[r.Category] = got[r.Category].Add(r.Amount)
	}
	if len(got) != 3 || !got["shopping.clothing"].Equal(dec("60")) || !got["other.misc"].Equal(dec("7")) ||
		!got["travel.flights"].Equal(dec("-80")) {
		t.Errorf("spends %v", got)
	}
}

func TestEnvelopeStatusRolloverAndLevels(t *testing.T) {
	me, partner, joint, own := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	rule := Rule{Mode: ModeDay, AnchorDay: 27}
	p := rule.PeriodAt(at("2026-11-30")) // 27.11..27.12
	e := Envelope{ID: uuid.New(), OwnerID: partner, Visibility: scope.Household, CategoryKey: "groceries",
		Amount: dec("400"), Rollover: true, Source: SourceShared, Since: at("2026-09-27")}
	rows := spends([]finport.Outflow{
		out(partner, joint, true, "2026-10-01", "-300", "groceries.supermarket"), // Sep 27 period: 100 left
		out(me, joint, true, "2026-11-01", "-450", "groceries"),                  // Oct 27 period: 50 over
		out(me, joint, true, "2026-11-28", "-280", "groceries.bakery"),           // this period
		out(me, own, false, "2026-11-29", "-99", "groceries"),                    // private account: not in a shared envelope
		out(me, joint, true, "2026-11-29", "-20", "dining"),                      // other category
		out(me, joint, true, "2026-09-20", "-1000", "groceries"),                 // before the envelope existed
	}, nil, fxport.Table{})
	status := func(e Envelope) EnvelopeStatus {
		return envelopeStatus(e, rule, p, rows, attribute([]Envelope{e}, me, rows), at("2026-11-30"))
	}
	st := status(e)
	if !st.Carry.Equal(dec("50")) || !st.Limit.Equal(dec("450")) || !st.Spent.Equal(dec("280")) || st.Percent != 62 ||
		st.Level != LevelOK {
		t.Errorf("status %+v", st)
	}
	if st.PayingAccount == nil || *st.PayingAccount != joint {
		t.Errorf("paying %v", st.PayingAccount)
	}
	e.Rollover = false
	st = status(e)
	if !st.Carry.IsZero() || st.Percent != 70 {
		t.Errorf("no rollover %+v", st)
	}
	// A private 'mine' envelope counts only the owner's own private accounts.
	mine := Envelope{ID: uuid.New(), OwnerID: me, Visibility: scope.Private, CategoryKey: "groceries", Amount: dec("100"),
		Source: SourceMine, Since: at("2026-11-27")}
	st = status(mine)
	if !st.Spent.Equal(dec("99")) || st.Level != LevelWarn || st.Percent != 99 {
		t.Errorf("mine %+v", st)
	}
	all := mine
	all.Source = SourceAll
	st = status(all)
	if !st.Spent.Equal(dec("379")) || st.Level != LevelOver {
		t.Errorf("all %+v", st)
	}
}

func TestUsage(t *testing.T) {
	for _, c := range []struct {
		spent, limit string
		pct          int
		lvl          string
	}{{"0", "100", 0, LevelOK}, {"79.99", "100", 79, LevelOK}, {"80", "100", 80, LevelWarn}, {"100", "100", 100, LevelOver},
		{"-5", "100", 0, LevelOK}, {"1", "0", 100, LevelOver}, {"0", "-10", 100, LevelOver}, {"0", "0", 0, LevelOK}} {
		pct, lvl := usage(dec(c.spent), dec(c.limit))
		if pct != c.pct || lvl != c.lvl {
			t.Errorf("%s/%s: %d %s", c.spent, c.limit, pct, lvl)
		}
	}
}

func TestAllowanceCountsOwnPrivateOnly(t *testing.T) {
	me, partner, own, card, joint := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	p := Rule{Mode: ModeMonth}.PeriodAt(at("2026-11-15"))
	rows := spends([]finport.Outflow{
		out(me, own, false, "2026-11-02", "-30", "dining"),
		out(me, card, false, "2026-11-03", "-20", "shopping"),
		out(me, own, false, "2026-11-04", "-500", "savings.deposit"),
		out(me, joint, true, "2026-11-05", "-60", "dining"),
		out(partner, uuid.New(), false, "2026-11-05", "-60", "dining"),
	}, nil, fxport.Table{})
	a := allowanceStatus(Allowance{Amount: dec("100")}, me, rows, attribute(nil, me, rows), p, at("2026-11-15"))
	if !a.Spent.Equal(dec("50")) || a.Percent != 50 || a.PayingAccount == nil || *a.PayingAccount != own {
		t.Errorf("all own %+v", a)
	}
	a = allowanceStatus(Allowance{Amount: dec("100"), AccountIDs: []uuid.UUID{card}}, me, rows, attribute(nil, me, rows), p, at("2026-11-15"))
	if !a.Spent.Equal(dec("20")) {
		t.Errorf("chosen %+v", a)
	}

	// Money in nobody categorised (a friend paying back) is no refund: it is not spending at all.
	// A categorised refund larger than the period's spending leaves nothing spent, never less.
	rows = spends([]finport.Outflow{
		out(me, own, false, "2026-11-02", "-30", "dining"),
		out(me, own, false, "2026-11-06", "250", ""),
	}, nil, fxport.Table{})
	a = allowanceStatus(Allowance{Amount: dec("200")}, me, rows, attribute(nil, me, rows), p, at("2026-11-15"))
	if !a.Spent.Equal(dec("30")) || !a.Remaining.Equal(dec("170")) {
		t.Errorf("uncategorised money in %+v", a)
	}
	rows = spends([]finport.Outflow{
		out(me, own, false, "2026-11-02", "-30", "dining"),
		out(me, own, false, "2026-11-06", "80", "dining"),
	}, nil, fxport.Table{})
	a = allowanceStatus(Allowance{Amount: dec("200")}, me, rows, attribute(nil, me, rows), p, at("2026-11-15"))
	if !a.Spent.IsZero() || !a.Remaining.Equal(dec("200")) || a.Percent != 0 {
		t.Errorf("refund over spending %+v", a)
	}
}

func TestPotStatus(t *testing.T) {
	today := at("2026-11-21")
	td := at("2027-06-30")
	p := Pot{ID: uuid.New(), Name: "Urlaub", Target: dec("2000"), TargetDate: &td}
	st := potStatus(p, dec("600"), true, today)
	// Nov..Jun = 8 months: 1400 / 8 = 175.
	if st.Progress != 30 || st.MonthsLeft == nil || *st.MonthsLeft != 8 || !st.MonthlyNeed.Equal(dec("175")) || st.Done {
		t.Errorf("dated %+v", st)
	}
	st = potStatus(p, dec("2100"), true, today)
	if !st.Done || st.Progress != 100 || !st.MonthlyNeed.IsZero() {
		t.Errorf("done %+v", st)
	}
	m := dec("150")
	q := Pot{Target: dec("1000"), Monthly: &m}
	if st = potStatus(q, dec("900"), true, today); !st.MonthlyNeed.Equal(dec("100")) {
		t.Errorf("monthly capped %+v", st)
	}
	if st = potStatus(q, decimal.Zero, false, today); st.Progress != 0 || st.Done || !st.MonthlyNeed.Equal(m) {
		t.Errorf("unknown %+v", st)
	}
	past := at("2026-10-01")
	p.TargetDate = &past
	if st = potStatus(p, dec("600"), true, today); !st.MonthlyNeed.Equal(dec("1400")) || *st.MonthsLeft != 0 {
		t.Errorf("past %+v", st)
	}
	if n := monthsUntil(at("2026-11-21"), at("2026-11-30")); n != 1 {
		t.Errorf("same month %d", n)
	}
	if n := monthsUntil(at("2026-11-21"), at("2026-12-01")); n != 1 {
		t.Errorf("next month early %d", n)
	}
}

func TestChunksAddUp(t *testing.T) {
	start, end := at("2026-11-27"), at("2026-12-27")
	cs := chunks(start, end, start, end, dec("100"))
	var sum decimal.Decimal
	for _, c := range cs {
		sum = sum.Add(c.amount)
	}
	if len(cs) != 5 || !sum.Equal(dec("100")) || !cs[0].day.Equal(start) {
		t.Errorf("chunks %v", cs)
	}
	// Clipped to the horizon.
	if cs := chunks(start, end, at("2026-12-01"), at("2026-12-11"), dec("100")); len(cs) != 2 || !cs[0].day.Equal(at("2026-12-04")) {
		t.Errorf("clipped %v", cs)
	}
	if chunks(end, start, start, end, dec("100")) != nil || chunks(start, end, start, end, decimal.Zero) != nil {
		t.Error("empty")
	}
	_ = time.UTC
}

// A private refund of a joint purchase never reaches a household envelope: both members see the
// purchase as booked there, and only the refund's owner nets it in their own view.
func TestSharedEnvelopeIgnoresPrivateRefund(t *testing.T) {
	a, b, joint, paypal := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	rule := Rule{Mode: ModeMonth}
	p := rule.PeriodAt(at("2026-11-20"))
	e := Envelope{ID: uuid.New(), OwnerID: a, Visibility: scope.Household, CategoryKey: "shopping", Amount: dec("100"),
		Source: SourceShared, Since: p.Start}
	purchase := out(a, joint, true, "2026-11-02", "-100", "shopping.clothing")
	refund := out(a, paypal, false, "2026-11-10", "60", "income.refunds")
	refund.StoryNet, refund.StoryAnchor = finport.StoryNetPurchase, purchase.ID
	// A sees the private story; B does not see the refund at all.
	rowsA := spends([]finport.Outflow{purchase, refund}, nil, fxport.Table{})
	rowsB := spends([]finport.Outflow{purchase}, nil, fxport.Table{})
	stA := envelopeStatus(e, rule, p, rowsA, attribute([]Envelope{e}, a, rowsA), at("2026-11-20"))
	stB := envelopeStatus(e, rule, p, rowsB, attribute([]Envelope{e}, b, rowsB), at("2026-11-20"))
	if !stA.Spent.Equal(dec("100")) || !stB.Spent.Equal(dec("100")) || stA.Percent != 100 || stB.Percent != 100 {
		t.Errorf("A %s %d%%, B %s %d%%", stA.Spent, stA.Percent, stB.Spent, stB.Percent)
	}
	// A shared refund a (possibly private) story nets is counted as booked in the household view too.
	jointRefund := out(a, joint, true, "2026-11-11", "30", "shopping.clothing")
	jointRefund.StoryNet, jointRefund.StoryAnchor = finport.StoryNetPurchase, purchase.ID
	loan := out(a, joint, true, "2026-11-12", "-20", "shopping")
	loan.StoryNet = finport.StoryNetNone
	rowsA = spends([]finport.Outflow{purchase, jointRefund, loan}, nil, fxport.Table{})
	rowsB = spends([]finport.Outflow{purchase, plain(jointRefund), plain(loan)}, nil, fxport.Table{}) // B: no story
	stA = envelopeStatus(e, rule, p, rowsA, attribute([]Envelope{e}, a, rowsA), at("2026-11-20"))
	stB = envelopeStatus(e, rule, p, rowsB, attribute([]Envelope{e}, b, rowsB), at("2026-11-20"))
	if !stA.Spent.Equal(stB.Spent) || !stA.Spent.Equal(dec("90")) {
		t.Errorf("story view A %s, B %s", stA.Spent, stB.Spent)
	}
}

func plain(o finport.Outflow) finport.Outflow {
	o.StoryNet, o.StoryAnchor = "", uuid.Nil
	return o
}

// One booking counts in one envelope: the most specific household one first, then the viewer's own
// ones, and the allowance gets only what no envelope took — so the totals add up.
func TestAttributionCountsOnce(t *testing.T) {
	me, joint, own := uuid.New(), uuid.New(), uuid.New()
	rule := Rule{Mode: ModeMonth}
	p := rule.PeriodAt(at("2026-11-20"))
	env := func(vis scope.Visibility, key, src string) Envelope {
		return Envelope{ID: uuid.New(), OwnerID: me, Visibility: vis, CategoryKey: key, Amount: dec("1000"), Source: src,
			Since: p.Start}
	}
	hhFood := env(scope.Household, "food", SourceShared)
	myFood := env(scope.Private, "food", SourceAll)
	shop := env(scope.Private, "shopping", SourceAll)
	clothes := env(scope.Private, "shopping.clothes", SourceMine)
	envs := []Envelope{shop, myFood, hhFood, clothes}
	rows := spends([]finport.Outflow{
		out(me, joint, true, "2026-11-02", "-100", "food.groceries"),  // household food
		out(me, own, false, "2026-11-03", "-40", "food"),              // my food
		out(me, own, false, "2026-11-04", "-70", "shopping.clothes"),  // clothes, not shopping
		out(me, joint, true, "2026-11-05", "-30", "shopping.clothes"), // shared: not 'mine' → shopping
		out(me, own, false, "2026-11-06", "-15", "dining"),            // allowance only
	}, nil, fxport.Table{})
	c := attribute(envs, me, rows)
	got := map[uuid.UUID]decimal.Decimal{}
	var total decimal.Decimal
	for _, e := range envs {
		st := envelopeStatus(e, rule, p, rows, c, at("2026-11-20"))
		got[e.ID] = st.Spent
		total = total.Add(st.Spent)
	}
	if !got[hhFood.ID].Equal(dec("100")) || !got[myFood.ID].Equal(dec("40")) || !got[clothes.ID].Equal(dec("70")) ||
		!got[shop.ID].Equal(dec("30")) || !total.Equal(dec("240")) {
		t.Errorf("attribution %v total %s", got, total)
	}
	a := allowanceStatus(Allowance{Amount: dec("100")}, me, rows, c, p, at("2026-11-20"))
	if !a.Spent.Equal(dec("15")) {
		t.Errorf("allowance %s", a.Spent)
	}
}

// A linked pot's plan stops at its target date and never adds up to more than is still missing.
func TestPotPlanStopsAtTarget(t *testing.T) {
	today := at("2026-11-21")
	rule := Rule{Mode: ModeMonth}
	cur := rule.PeriodAt(today)
	sum := func(cs []chunk) (decimal.Decimal, time.Time) {
		var t decimal.Decimal
		var last time.Time
		for _, c := range cs {
			t, last = t.Add(c.amount), c.day
		}
		return t, last
	}
	td := at("2027-01-31")
	dated := potStatus(Pot{Target: dec("600"), TargetDate: &td}, dec("0"), true, today)
	total, last := sum(potPlan(dated, rule, cur, today))
	if !total.Equal(dec("600")) || !last.Equal(at("2027-01-01")) {
		t.Errorf("dated pot %s until %s", total, last)
	}
	m := dec("50")
	monthly := potStatus(Pot{Target: dec("100"), Monthly: &m}, dec("0"), true, today)
	cs := potPlan(monthly, rule, cur, today)
	if total, last = sum(cs); len(cs) != 2 || !total.Equal(dec("100")) || !last.Equal(at("2027-01-01")) {
		t.Errorf("monthly pot %v", cs)
	}
	// The target date falls within this period: the rest is planned today.
	soon := at("2026-11-28")
	cs = potPlan(potStatus(Pot{Target: dec("300"), TargetDate: &soon}, dec("100"), true, today), rule, cur, today)
	if len(cs) != 1 || !cs[0].amount.Equal(dec("200")) || !cs[0].day.Equal(today) {
		t.Errorf("due pot %v", cs)
	}
	if cs := potPlan(potStatus(Pot{Target: dec("300"), TargetDate: &td}, dec("300"), true, today), rule, cur, today); len(cs) != 0 {
		t.Errorf("done pot %v", cs)
	}
}

// A split booking (finance §9.47) counts part by part: each part in its own envelope, a part named
// for a member in that member's view (allowance) and never in a household envelope — and the parts
// together are the booking, never more.
func TestSplitPartsCountOnce(t *testing.T) {
	a, b, joint := uuid.New(), uuid.New(), uuid.New()
	rule := Rule{Mode: ModeMonth}
	p := rule.PeriodAt(at("2026-11-20"))
	dm := out(a, joint, true, "2026-11-10", "-30", "work.equipment")
	dm.Parts = []finport.OutflowPart{{CategoryKey: "groceries.drugstore", Amount: dec("-6.05")},
		{CategoryKey: "work.equipment", Amount: dec("-19.95")}, {CategoryKey: "groceries.supermarket", Amount: dec("-4"), PersonID: b}}
	hhGroceries := Envelope{ID: uuid.New(), OwnerID: a, Visibility: scope.Household, CategoryKey: "groceries", Amount: dec("100"),
		Source: SourceShared, Since: p.Start}
	hhWork := Envelope{ID: uuid.New(), OwnerID: a, Visibility: scope.Household, CategoryKey: "work", Amount: dec("100"),
		Source: SourceShared, Since: p.Start}
	envs := []Envelope{hhGroceries, hhWork}
	for _, viewer := range []uuid.UUID{a, b} {
		rows := spends([]finport.Outflow{dm}, nil, fxport.Table{})
		total := decimal.Zero
		for _, r := range rows {
			total = total.Add(r.Amount)
		}
		if len(rows) != 3 || !total.Equal(dec("30")) {
			t.Fatalf("rows %d total %s", len(rows), total)
		}
		c := attribute(envs, viewer, rows)
		g := envelopeStatus(hhGroceries, rule, p, rows, c, at("2026-11-20"))
		w := envelopeStatus(hhWork, rule, p, rows, c, at("2026-11-20"))
		if !g.Spent.Equal(dec("6.05")) || !w.Spent.Equal(dec("19.95")) {
			t.Fatalf("viewer %s: groceries %s, work %s", viewer, g.Spent, w.Spent)
		}
		al := allowanceStatus(Allowance{Amount: dec("50")}, viewer, rows, c, p, at("2026-11-20"))
		want := "0"
		if viewer == b {
			want = "4"
		}
		if !al.Spent.Equal(dec(want)) {
			t.Fatalf("viewer %s allowance %s, want %s", viewer, al.Spent, want)
		}
	}
	// A private booking's parts are its owner's, whoever an item was for.
	own := out(a, uuid.New(), false, "2026-11-11", "-10", "shopping")
	own.Parts = []finport.OutflowPart{{CategoryKey: "shopping", Amount: dec("-6")}, {CategoryKey: "groceries", Amount: dec("-4"), PersonID: b}}
	rows := spends([]finport.Outflow{own}, nil, fxport.Table{})
	al := allowanceStatus(Allowance{Amount: dec("50")}, a, rows, attribute(nil, a, rows), p, at("2026-11-20"))
	if !al.Spent.Equal(dec("10")) {
		t.Fatalf("owner's allowance %s", al.Spent)
	}
}
