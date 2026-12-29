package fx

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func d(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func table() Table {
	return NewTable(map[string][]Quote{
		"usd": {{Day: d("2026-11-20"), PerEUR: dec("1.0500")}, {Day: d("2026-11-19"), PerEUR: dec("1.0400")}},
		"RUB": {{Day: d("2022-03-01"), PerEUR: dec("117.30")}},
	})
}

func TestToEURUsesTheDaysFixing(t *testing.T) {
	eur, q, ok := table().ToEUR(dec("-50"), "USD", d("2026-11-19"))
	if !ok || !eur.Equal(dec("-48.08")) || !q.Day.Equal(d("2026-11-19")) {
		t.Fatalf("got %s %v %v", eur, q, ok)
	}
}

func TestWeekendFallsBackToFriday(t *testing.T) {
	// 2026-11-21 is a Saturday, 2026-11-22 a Sunday: Friday's fixing holds.
	for _, day := range []string{"2026-11-21", "2026-11-22"} {
		eur, q, ok := table().ToEUR(dec("105"), "USD", d(day))
		if !ok || !eur.Equal(dec("100")) || !q.Day.Equal(d("2026-11-20")) {
			t.Fatalf("%s: got %s %v %v", day, eur, q, ok)
		}
	}
}

func TestNoRateBeforeTheFirstFixingOrLongAfterTheLast(t *testing.T) {
	if _, _, ok := table().ToEUR(dec("1"), "USD", d("2026-11-18")); ok {
		t.Error("a day before the first fixing converted")
	}
	if _, _, ok := table().ToEUR(dec("1"), "RUB", d("2026-11-18")); ok {
		t.Error("a discontinued currency converted years later")
	}
	if _, _, ok := table().ToEUR(dec("1"), "CHF", d("2026-11-20")); ok {
		t.Error("an unknown currency converted")
	}
}

func TestEURConvertsToItself(t *testing.T) {
	for _, c := range []string{"", "EUR", " eur "} {
		eur, q, ok := Table{}.ToEUR(dec("12.34"), c, d("2026-11-20"))
		if !ok || !eur.Equal(dec("12.34")) || !q.Day.IsZero() {
			t.Errorf("%q: %s %v %v", c, eur, q, ok)
		}
	}
	if StampOf(dec("1"), "EUR", Quote{}) != nil {
		t.Error("EUR got a stamp")
	}
}

func TestFromEUR(t *testing.T) {
	v, ok := table().FromEUR(dec("100"), "USD", d("2026-11-20"))
	if !ok || !v.Equal(dec("105")) {
		t.Fatalf("%s %v", v, ok)
	}
}

func TestLoadSkipsEURAndNilReader(t *testing.T) {
	tb, err := Load(t.Context(), nil, scope.Scope{}, []string{"USD"}, d("2026-01-01"), d("2026-02-01"))
	if err != nil || !tb.Empty() {
		t.Fatal(tb, err)
	}
	r := &recReader{}
	if _, err := Load(t.Context(), r, scope.Scope{}, []string{"EUR", "", "usd", "USD", "chf"}, d("2026-02-01"), d("2026-01-01")); err != nil {
		t.Fatal(err)
	}
	if len(r.ccys) != 2 || r.ccys[0] != "CHF" || r.ccys[1] != "USD" || r.from.After(r.to) {
		t.Fatalf("asked %v %v %v", r.ccys, r.from, r.to)
	}
	r.ccys = nil
	if _, err := Load(t.Context(), r, scope.Scope{}, []string{"EUR", ""}, d("2026-01-01"), d("2026-02-01")); err != nil || r.ccys != nil {
		t.Fatal("asked for EUR only")
	}
}

type recReader struct {
	ccys     []string
	from, to time.Time
}

func (r *recReader) Table(_ context.Context, _ scope.Scope, ccys []string, from, to time.Time) (Table, error) {
	r.ccys, r.from, r.to = ccys, from, to
	return Table{}, nil
}

func TestSplitToEURAddsUp(t *testing.T) {
	tb := NewTable(map[string][]Quote{"USD": {{Day: d("2026-11-20"), PerEUR: dec("1.07")}}})
	parts := []Decimal{dec("-33.33"), dec("-33.33"), dec("-33.34")}
	eur, out, _, ok := tb.SplitToEUR(dec("-100"), parts, "USD", d("2026-11-20"))
	if !ok || !eur.Equal(dec("-93.46")) {
		t.Fatalf("%s %v", eur, ok)
	}
	sum := decimal.Zero
	for _, p := range out {
		sum = sum.Add(p)
	}
	if !sum.Equal(eur) {
		t.Fatalf("parts %v add up to %s, total %s", out, sum, eur)
	}
}

type Decimal = decimal.Decimal
