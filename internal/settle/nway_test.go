package settle

import (
	"math/rand/v2"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The N-way settle-up (ADR 0008 §5, H7): the transfer plan settles every balance with at most N−1
// transfers, for any household size, split and history.

func cents(n int64) decimal.Decimal { return decimal.New(n, -2) }

func members(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}

// checkPlan applies ts to bal and fails unless every balance is then zero, there are at most N−1
// transfers, each positive, paid by a debtor to a creditor.
func checkPlan(t *testing.T, ms []uuid.UUID, bal map[uuid.UUID]decimal.Decimal, ts []Transfer) {
	t.Helper()
	if len(ms) > 0 && len(ts) > len(ms)-1 {
		t.Fatalf("%d transfers for %d members", len(ts), len(ms))
	}
	after := map[uuid.UUID]decimal.Decimal{}
	for _, m := range ms {
		after[m] = bal[m].Round(2)
	}
	for _, x := range ts {
		if x.Amount.Sign() <= 0 || x.PayerID == x.PayeeID {
			t.Fatalf("transfer %+v", x)
		}
		if bal[x.PayerID].Sign() >= 0 || bal[x.PayeeID].Sign() <= 0 {
			t.Fatalf("transfer %+v from a balance of %s to one of %s", x, bal[x.PayerID], bal[x.PayeeID])
		}
		after[x.PayerID] = after[x.PayerID].Add(x.Amount)
		after[x.PayeeID] = after[x.PayeeID].Sub(x.Amount)
	}
	for _, m := range ms {
		if !after[m].IsZero() {
			t.Fatalf("balance %s left after the plan (before %v, plan %+v)", after[m], bal, ts)
		}
	}
}

// Property: random balances in cents summing to zero, 1 to 12 members, some of them zero.
func TestSettlementsProperty(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 2027))
	for range 5000 {
		n := 1 + r.IntN(12)
		ms := members(n)
		bal := map[uuid.UUID]decimal.Decimal{}
		var sum int64
		for i, m := range ms[:n-1] {
			v := int64(0)
			if r.IntN(5) > 0 {
				v = r.Int64N(2_000_000) - 1_000_000
			}
			if i%4 == 3 {
				v = sum * -1 / 3 // equal debts and credits now and then (ties)
			}
			bal[m] = cents(v)
			sum += v
		}
		bal[ms[n-1]] = cents(-sum)
		ts := settlements(ms, bal, decimal.Zero)
		checkPlan(t, ms, bal, ts)
		if allSettled(ms, bal) != (len(ts) == 0) {
			t.Fatalf("settled %v with %d transfers", allSettled(ms, bal), len(ts))
		}
		// The same balances give the same plan (members' order breaks ties).
		again := settlements(ms, bal, decimal.Zero)
		for i := range ts {
			if !ts[i].Amount.Equal(again[i].Amount) || ts[i].PayerID != again[i].PayerID || ts[i].PayeeID != again[i].PayeeID {
				t.Fatalf("plan differs: %+v vs %+v", ts, again)
			}
		}
	}
}

// Property through the ledger: random households (2 to 7 members), splits, months of costs and
// deposits, transfers and adjustments between any two members; the plan's transfers, recorded as
// settlements, bring every balance to zero.
func TestSettlementsSettleTheLedger(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 5))
	start := day(2026, 1, 1)
	for range 1500 {
		n := 2 + r.IntN(6)
		ms := members(n)
		st := Settings{Mode: []string{ModeEqual, ModeFixed, ModeIncome}[r.IntN(3)]}
		incomes := map[uuid.UUID]decimal.Decimal{}
		if st.Mode == ModeFixed {
			st.FixedShares = map[uuid.UUID]decimal.Decimal{}
			rest := int64(10000)
			for i, m := range ms {
				v := rest
				if i < n-1 {
					v = r.Int64N(rest + 1)
				}
				st.FixedShares[m] = cents(v)
				rest -= v
			}
			st.FixedUserID, st.FixedPct = ms[0], st.FixedShares[ms[0]]
		}
		for _, m := range ms {
			incomes[m] = cents(100_000 + r.Int64N(1_000_000))
		}
		pct, _ := shares(st, ms, incomes)
		var sumPct decimal.Decimal
		for _, m := range ms {
			sumPct = sumPct.Add(pct[m])
		}
		if !sumPct.Equal(hundred) {
			t.Fatalf("shares sum to %s: %v", sumPct, pct)
		}
		var contribs []Contribution
		for k := range 1 + r.IntN(30) {
			kind := KindCost
			if k%5 == 4 {
				kind = KindDeposit
			}
			contribs = append(contribs, Contribution{OwnerID: ms[r.IntN(n)], Month: start.AddDate(0, r.IntN(6), 0), Kind: kind,
				Category: "groceries", Amount: cents(1 + r.Int64N(50_000)), Count: 1})
		}
		var entries []Entry
		for range r.IntN(6) {
			a, b := r.IntN(n), r.IntN(n)
			if a == b {
				continue
			}
			entries = append(entries, Entry{ID: uuid.New(), OwnerID: ms[a], Kind: EntryAdjustment, Source: SourceManual,
				PayerID: ms[a], PayeeID: ms[b], Amount: cents(1 + r.Int64N(20_000)), Day: start.AddDate(0, 0, r.IntN(150))})
		}
		markCounted(entries)
		_, bal := ledger(start, ms, pct, contribs, entries)
		var sum decimal.Decimal
		for _, m := range ms {
			sum = sum.Add(bal[m])
		}
		if !sum.IsZero() {
			t.Fatalf("balances sum to %s", sum)
		}
		ts := settlements(ms, bal, decimal.NewFromInt(20))
		checkPlan(t, ms, bal, ts)
		for _, x := range ts {
			entries = append(entries, Entry{ID: uuid.New(), OwnerID: x.PayerID, Kind: EntryTransfer, Source: SourceManual,
				PayerID: x.PayerID, PayeeID: x.PayeeID, Amount: x.Amount, Day: start.AddDate(0, 7, 0)})
		}
		markCounted(entries)
		_, bal = ledger(start, ms, pct, contribs, entries)
		if !allSettled(ms, bal) {
			t.Fatalf("not settled after the plan: %v", bal)
		}
	}
}

// Two members: the plan is the one transfer of the two-member balance, due from the threshold on,
// and the old figures (balance, proposal) are what they were.
func TestSettlementsTwoMembersMatchTheBalance(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	ms := []uuid.UUID{a, b}
	for _, v := range []string{"400", "-12.34", "0", "19.99", "20"} {
		bal := map[uuid.UUID]decimal.Decimal{a: d(v), b: d(v).Neg()}
		ts := settlements(ms, bal, d("20"))
		bl := balanceOf(ms, bal)
		if bl.Settled() {
			if len(ts) != 0 {
				t.Fatalf("%s: %+v", v, ts)
			}
			continue
		}
		if len(ts) != 1 || ts[0].PayerID != bl.DebtorID || ts[0].PayeeID != bl.CreditorID || !ts[0].Amount.Equal(bl.Amount) {
			t.Fatalf("%s: plan %+v, balance %+v", v, ts, bl)
		}
		if p := proposalOf(bl, d("20"), map[uuid.UUID]decimal.Decimal{a: hundred.Div(decimal.NewFromInt(2)),
			b: hundred.Div(decimal.NewFromInt(2))}, nil); (p != nil) != ts[0].Due {
			t.Fatalf("%s: proposal %+v, due %v", v, p, ts[0].Due)
		}
	}
}

// Three members: greedy matching, largest debt to largest credit; due by the payer's total.
func TestSettlementsThree(t *testing.T) {
	ms := members(4)
	a, b, c, e := ms[0], ms[1], ms[2], ms[3]
	bal := map[uuid.UUID]decimal.Decimal{a: d("300"), b: d("-250"), c: d("-15"), e: d("-35")}
	ts := settlements(ms, bal, d("20"))
	want := []Transfer{{PayerID: b, PayeeID: a, Amount: d("250"), Due: true}, {PayerID: e, PayeeID: a, Amount: d("35"), Due: true},
		{PayerID: c, PayeeID: a, Amount: d("15"), Due: false}}
	if len(ts) != len(want) {
		t.Fatalf("plan %+v", ts)
	}
	for i := range want {
		if ts[i].PayerID != want[i].PayerID || ts[i].PayeeID != want[i].PayeeID || !ts[i].Amount.Equal(want[i].Amount) ||
			ts[i].Due != want[i].Due {
			t.Fatalf("transfer %d = %+v, want %+v", i, ts[i], want[i])
		}
	}
}

// The fixed split of three or more: the shares as set; shares that do not name exactly the members,
// or do not sum to 100, split equally.
func TestSharesFixedN(t *testing.T) {
	ms := members(3)
	st := Settings{Mode: ModeFixed, FixedUserID: ms[0], FixedPct: d("50"),
		FixedShares: map[uuid.UUID]decimal.Decimal{ms[0]: d("50"), ms[1]: d("30"), ms[2]: d("20")}}
	pct, reason := shares(st, ms, nil)
	if reason != ReasonFixed || !pct[ms[0]].Equal(d("50")) || !pct[ms[1]].Equal(d("30")) || !pct[ms[2]].Equal(d("20")) {
		t.Fatalf("%v %s", pct, reason)
	}
	four := append(ms, uuid.New())
	if pct, reason := shares(st, four, nil); reason != ReasonEqual || !pct[four[0]].Equal(d("25")) {
		t.Fatalf("a member joined: %v %s", pct, reason)
	}
	st.FixedShares[ms[2]] = d("21")
	if _, reason := shares(st, ms, nil); reason != ReasonEqual {
		t.Fatalf("101 %%: %s", reason)
	}
	// Two members with shares left from a larger household (one left since; fixed_pct then holds the
	// last setter's N-way share) split equally until the split is set again.
	st.FixedPct = d("33.34")
	if pct, reason := shares(st, ms[:2], nil); reason != ReasonEqual || !pct[ms[1]].Equal(d("50")) {
		t.Fatalf("two members, shares left: %v %s", pct, reason)
	}
	st.FixedShares = nil
	if pct, reason := shares(st, ms[:2], nil); reason != ReasonFixed || !pct[ms[1]].Equal(d("66.66")) {
		t.Fatalf("two members: %v %s", pct, reason)
	}
	// Equal thirds: the last member takes the rounding.
	pct, _ = shares(Settings{Mode: ModeEqual}, ms, nil)
	if !pct[ms[0]].Equal(d("33.33")) || !pct[ms[2]].Equal(d("33.34")) {
		t.Fatalf("thirds %v", pct)
	}
}

func TestTaskTextN(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	name := func(id uuid.UUID) string { return map[uuid.UUID]string{a: "A", b: "B"}[id] }
	title, notes := taskTextN("en", []Transfer{{PayeeID: a, Amount: d("12.5")}, {PayeeID: b, Amount: d("1000")}}, name)
	if title != "Settle up: transfer €1,012.50 in 2 transfers" || notes !=
		"Shared household costs: who owes whom. Transfer €12.50 — A; €1,000.00 — B. Each bank transfer settles its part by itself once it arrives." {
		t.Fatalf("%q %q", title, notes)
	}
	title, _ = taskTextN("ru", []Transfer{{PayeeID: b, Amount: d("40")}}, name)
	if title != "Рассчитаться: перевести 40,00\u00a0€ — B" {
		t.Fatalf("%q", title)
	}
}
