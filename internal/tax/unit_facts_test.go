package tax

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// A member's balances_at aggregate sums only the member's own private accounts, by kind and currency,
// with unknown values counted apart, and carries no account id or name.
func TestAggregateBalances(t *testing.T) {
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	me, other := uuid.New(), uuid.New()
	v := func(s string) *decimal.Decimal { d := decimal.RequireFromString(s); return &d }
	secret := uuid.New()
	bs := []taxsys.Balance{
		{SubjectID: secret, OwnerID: me, Kind: "savings", Label: "Secret savings", Currency: "EUR", Amount: v("1000.10"),
			Origin: taxsys.OriginComputed},
		{SubjectID: uuid.New(), OwnerID: me, Kind: "savings", Currency: "EUR", Amount: v("0.905"), Origin: taxsys.OriginEntered},
		{SubjectID: uuid.New(), OwnerID: me, Kind: "broker", Currency: "EUR", Origin: taxsys.OriginUnknown},
		{SubjectID: uuid.New(), OwnerID: me, Kind: "checking", Currency: "USD", Amount: v("5"), Origin: taxsys.OriginProvider},
		// The household's account and another member's are not this member's to tell.
		{SubjectID: uuid.New(), OwnerID: me, Shared: true, Kind: "checking", Currency: "EUR", Amount: v("700"), Origin: taxsys.OriginProvider},
		{SubjectID: uuid.New(), OwnerID: other, Kind: "savings", Currency: "EUR", Amount: v("9"), Origin: taxsys.OriginProvider},
	}
	r := taxsys.On(taxsys.FactBalancesAt, jan)
	got, err := aggregateBalances(me, r, bs)
	if err != nil {
		t.Fatal(err)
	}
	agg := got.(BalanceAggregate)
	if agg.On != "2026-01-01" || agg.Accounts != 3 || agg.Unknown != 1 || len(agg.Totals) != 3 {
		t.Fatalf("aggregate %+v", agg)
	}
	want := []struct {
		kind, cur, amount string
		accounts, unknown int
	}{{"broker", "EUR", "0", 0, 1}, {"checking", "USD", "5", 1, 0}, {"savings", "EUR", "1001.01", 2, 0}}
	for i, w := range want {
		g := agg.Totals[i]
		if g.Kind != w.kind || g.Currency != w.cur || !g.Amount.Equal(decimal.RequireFromString(w.amount)) || g.Accounts != w.accounts ||
			g.Unknown != w.unknown {
			t.Errorf("total %d: %+v, want %+v", i, g, w)
		}
	}
	if o := agg.Totals[2].Origins; o["computed"] != 1 || o["entered"] != 1 {
		t.Errorf("origins %v", o)
	}
	raw, err := json.Marshal(agg)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{secret.String(), "Secret", other.String(), me.String()} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("aggregate names %q: %s", leak, raw)
		}
	}
	if _, err := aggregateBalances(me, r, "not balances"); err == nil {
		t.Error("a value of another type is accepted")
	}
	if got, err := aggregateBalances(me, r, nil); err != nil || got.(BalanceAggregate).Accounts != 0 {
		t.Errorf("no balances: %v %v", got, err)
	}
}

// A stored kind is the fact kind, with the day of a fact on a date, in tax_unit_facts.kind's shape.
func TestUnitFactKey(t *testing.T) {
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		r    taxsys.FactRequest
		want string
	}{
		{taxsys.On(taxsys.FactBalancesAt, jan), "balances_at.20260101"},
		{taxsys.FactRequest{Kind: taxsys.FactWages}, "wages"},
		{taxsys.On("nl:box3", jan), "nl:box3.20260101"},
	} {
		if got := unitFactKey(c.r); got != c.want || !taxsys.FactKind(got).Valid() {
			t.Errorf("%v: %q", c.r, got)
		}
	}
}

// The German system needs no unit fact: nothing is aggregated, nothing is asked of a partner.
func TestUnitFactNeedsGerman(t *testing.T) {
	s := &Service{}
	for _, y := range (deSystem{}).Years() {
		if n := s.unitFactNeedsOf(y.Year); len(n) != 0 {
			t.Errorf("%d needs %v", y.Year, n)
		}
	}
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.unitNeedsFor = func(int) []taxsys.FactRequest {
		return []taxsys.FactRequest{{Kind: taxsys.FactWages}, taxsys.On(taxsys.FactBalancesAt, jan), {Kind: taxsys.FactBalancesAt}}
	}
	if n := s.unitFactNeeds(deSystem{}, 2025); len(n) != 1 || unitFactKey(n[0]) != "balances_at.20260101" {
		t.Errorf("needs %v: only a valid request of a kind with an aggregator", n)
	}
}

// core:PRIV01 names each other member whose needed aggregate is missing; "pending" while the member
// opted in and the job has not written it; private to the viewer.
func TestUnitFactDrafts(t *testing.T) {
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b, c := UnitSharingMember{PersonID: uuid.New(), UserID: uuid.New(), DisplayName: "B"},
		UnitSharingMember{PersonID: uuid.New(), UserID: uuid.New(), DisplayName: "C", Shared: true}
	d := UnitSharingMember{PersonID: uuid.New(), UserID: uuid.New(), DisplayName: "D", Shared: true}
	st := unitFactsState{needs: []taxsys.FactRequest{taxsys.On(taxsys.FactBalancesAt, jan)}, members: []UnitSharingMember{b, c, d},
		facts: []UnitFact{{OwnerID: d.UserID, Key: "balances_at.20260101"}, {OwnerID: c.UserID, Key: "balances_at.20250101"}}}
	ds := st.drafts(2026)
	if len(ds) != 2 {
		t.Fatalf("drafts %+v", ds)
	}
	if ds[0].RuleID != RulePrivNotShared || ds[0].Key != b.PersonID.String() || ds[0].Variant != "" || !ds[0].Private ||
		ds[0].Params["member"] != "B" || ds[0].Params["facts"] != "balances_at.20260101" || ds[0].Params["year"] != "2026" {
		t.Errorf("B: %+v", ds[0])
	}
	if ds[1].Key != c.PersonID.String() || ds[1].Variant != "pending" {
		t.Errorf("C: %+v", ds[1])
	}
	if len((unitFactsState{members: []UnitSharingMember{b}}).drafts(2026)) != 0 {
		t.Error("PRIV01 without a needed unit fact")
	}
	for _, k := range []string{RulePrivNotShared, RulePrivNotShared + ".pending"} {
		if _, ok := findingTexts[k]; !ok {
			t.Errorf("no text for %s", k)
		}
	}
}
