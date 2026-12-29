package equateplus

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	fx "github.com/siriusfreak/lifeholder/sdk/ports/fx"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// vestQuotes: 1 EUR = 1.10 USD until April, 1.20 USD from mid May (synthetic).
func vestQuotes() map[string][]fx.Quote {
	return map[string][]fx.Quote{"USD": {
		{Day: eqpDay("2026-01-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-02-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-03-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-04-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-05-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-06-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-07-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-08-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-09-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-10-10"), PerEUR: d("1.20")},
	}}
}

func vestRates() fx.Table { return fx.NewTable(vestQuotes()) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

// payslipVest is a payslip vest of the month period with invest's window around it (20 days before
// the month to 10 days after).
func payslipVest(period, value string, soldToCover *decimal.Decimal) invest.PayslipVest {
	p := eqpDay(period)
	end := time.Date(p.Year(), p.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	return invest.PayslipVest{From: p.AddDate(0, 0, -20), To: end.AddDate(0, 0, 10), Value: d(value), SoldToCover: soldToCover}
}

// payslipVests are three invented payslip vests: the February vest on the March payslip with a
// sell-to-cover (13 770 €, 6 000 € sold), the May vest on the June payslip with one (18 000 €,
// 8 000 €), the August vest on the September payslip with the tax from the wage (15 000 €).
func payslipVests() []invest.PayslipVest {
	return []invest.PayslipVest{payslipVest("2026-03-01", "13770", dp("6000")), payslipVest("2026-06-01", "18000", dp("8000")),
		payslipVest("2026-09-01", "15000", nil)}
}

// closeVests: a sell-to-cover vest 3 % off in value but exact in tax, and one without that is only
// 2 % off in value.
func closeVests() []invest.PayslipVest {
	return []invest.PayslipVest{payslipVest("2026-06-01", "18540", dp("8000")), payslipVest("2026-09-01", "18360", nil)}
}

// twinVests: two payslip vests of the same value and no tax to tell them apart.
func twinVests() []invest.PayslipVest {
	return append(payslipVests(), payslipVest("2026-08-01", "15000", nil))
}

func esppVests() []invest.PayslipVest {
	v := payslipVest("2026-06-01", "18000", nil)
	v.Purchase = true
	return []invest.PayslipVest{v}
}

// vestAllocs are the downloads of February (13 500 € at 1.10, tax 6 000 €), May (18 000 € at 1.20,
// tax 8 000 €), August (15 000 € at 1.20, the tax from the wage) and one nothing is near.
func vestAllocs(t *testing.T) (february, may, august, far invest.EquatePlusAllocations) {
	t.Helper()
	read := func(b []byte) invest.EquatePlusAllocations {
		a, err := parseAllocations(b)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	return read(allocVest("66.0000", "US$ 6,600.00", "225")), read(allocVest("120.0000", "US$ 9,600.00", "180")),
		read(allocVest("120.0000", "US$ 7,200.00", "150")), read(allocVest("10.0000", "US$ 100.00", "10"))
}

func TestMatchVest(t *testing.T) {
	february, may, august, far := vestAllocs(t)
	vs := payslipVests()
	for name, c := range map[string]struct {
		a    invest.EquatePlusAllocations
		want int
	}{"february": {february, 0}, "may": {may, 1}, "august": {august, 2}} {
		ranked, best, amb := MatchVest(c.a, vs, vestRates(), nil)
		if best != c.want || amb {
			t.Errorf("%s: %d (ambiguous %v) of %+v", name, best, amb, ranked)
		}
	}
	// February: the payslip's value is 2 % off the plan's; the tax matches the sell-to-cover.
	ranked, _, _ := MatchVest(february, vs, vestRates(), nil)
	if m := ranked[0]; m.Index != 0 || m.TaxOff == nil || !m.TaxOff.IsZero() || m.ValueOff.LessThan(d("0.019")) {
		t.Errorf("february deviations %+v", m)
	}
	// Payroll values the shares its own way: exact in tax beats closer in value.
	if _, best, amb := MatchVest(may, closeVests(), vestRates(), nil); best != 0 || amb {
		t.Errorf("tax decides: %d %v", best, amb)
	}
	// Ambiguous twins, unless the day is given.
	if _, best, amb := MatchVest(august, twinVests(), vestRates(), nil); best != -1 || !amb {
		t.Errorf("twin: %d %v", best, amb)
	}
	day := eqpDay("2026-09-15")
	if _, best, amb := MatchVest(august, twinVests(), vestRates(), &day); best != 2 || amb {
		t.Errorf("twin with the day: %d %v", best, amb)
	}
	// Nothing near: no match.
	if _, best, amb := MatchVest(far, vs, vestRates(), nil); best != -1 || amb {
		t.Errorf("far: %d", best)
	}
	// ESPP purchases are no RSU vests.
	if ranked, _, _ := MatchVest(may, esppVests(), vestRates(), nil); len(ranked) != 0 {
		t.Errorf("espp %+v", ranked)
	}
}
