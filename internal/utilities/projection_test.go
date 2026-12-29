package utilities

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dec(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func reading(d string, v string) Reading {
	return Reading{ID: uuid.New(), ReadOn: day(d), Value: decimal.RequireFromString(v)}
}

// Acceptance: three readings and a 90 € Abschlag give the projected annual balance within ±5 % on the
// fixture: a flat 8 kWh a day at 32 ct/kWh plus 120 € Grundpreis is 2922 kWh and 1055.04 € a year against
// twelve Abschläge of 90 € (1080 €).
func TestProjectionFixture(t *testing.T) {
	c := Contract{Kind: KindElectricity, Unit: UnitKWh, UnitPriceCt: dec("32"), BasePriceYear: dec("120"), Abschlag: dec("90"),
		PeriodStart: ptr(day("2026-01-01"))}
	rs := []Reading{reading("2026-01-01", "10000"), reading("2026-02-01", "10248"), reading("2026-03-15", "10584")}
	p, why := Project(c, rs, nil, day("2026-03-20"))
	if why != "" {
		t.Fatal(why)
	}
	truthUnits := 8 * 365.25
	truthCost := truthUnits*0.32 + 120
	within := func(name string, got decimal.Decimal, want float64) {
		g, _ := got.Float64()
		if g < want*0.95 || g > want*1.05 {
			t.Errorf("%s = %.2f, want %.2f ±5 %%", name, g, want)
		}
	}
	within("annual kWh", p.AnnualBilled, truthUnits)
	within("cost", p.Cost, truthCost)
	if !p.Planned || !p.Abschlaege.Equal(decimal.NewFromInt(1080)) {
		t.Errorf("abschläge %s planned %v", p.Abschlaege, p.Planned)
	}
	// The balance: 1080 − cost; within 5 % of the cost of the truth.
	b, _ := p.Balance.Float64()
	if d := b - (1080 - truthCost); d > truthCost*0.05 || d < -truthCost*0.05 {
		t.Errorf("balance %.2f, truth %.2f", b, 1080-truthCost)
	}
	if p.OverThreshold() {
		t.Errorf("gap %s over the threshold", p.GapPct)
	}
}

func ptr[T any](v T) *T { return &v }

func TestProjectionPaidAndGap(t *testing.T) {
	c := Contract{Kind: KindElectricity, Unit: UnitKWh, UnitPriceCt: dec("40"), BasePriceYear: dec("150"), Abschlag: dec("60"),
		PeriodStart: ptr(day("2025-10-01"))}
	rs := []Reading{reading("2025-10-01", "500"), reading("2025-12-01", "1100"), reading("2026-01-30", "1700")}
	paid := []MonthPaid{{Month: day("2025-10-01"), Amount: decimal.NewFromInt(60), Count: 1},
		{Month: day("2025-11-01"), Amount: decimal.NewFromInt(60), Count: 1},
		{Month: day("2025-12-01"), Amount: decimal.NewFromInt(60), Count: 1},
		{Month: day("2025-09-01"), Amount: decimal.NewFromInt(60), Count: 1}} // before the period
	p, why := Project(c, rs, paid, day("2026-02-01"))
	if why != "" {
		t.Fatal(why)
	}
	if !p.PeriodFrom.Equal(day("2025-10-01")) || !p.PeriodTo.Equal(day("2026-10-01")) {
		t.Errorf("period %v–%v", p.PeriodFrom, p.PeriodTo)
	}
	if p.PaidMonths != 3 || !p.PaidSoFar.Equal(decimal.NewFromInt(180)) || !p.Abschlaege.Equal(decimal.NewFromInt(720)) {
		t.Errorf("paid %d %s abschläge %s", p.PaidMonths, p.PaidSoFar, p.Abschlaege)
	}
	// 10 kWh/day → ≈ 3652 kWh × 0.40 + 150 ≈ 1611 €: Nachzahlung ≈ 891 €.
	if !p.Balance.IsNegative() || !p.OverThreshold() || p.SuggestedAbschlag.LessThan(decimal.NewFromInt(130)) {
		t.Errorf("balance %s gap %s suggested %s", p.Balance, p.GapPct, p.SuggestedAbschlag)
	}
}

func TestProjectionGasSeasonal(t *testing.T) {
	// A winter span holds a large share of the year's heating: the annual figure is far below the linear one.
	c := Contract{Kind: KindGas, Unit: UnitM3, UnitPriceCt: dec("12"), Abschlag: dec("100")}
	rs := []Reading{reading("2026-01-01", "1000"), reading("2026-02-01", "1170")}
	p, why := Project(c, rs, nil, day("2026-02-05"))
	if why != "" {
		t.Fatal(why)
	}
	// January holds 170 ‰: 170 m³ → 1000 m³ a year; × 10.5 kWh/m³ (estimated factor).
	if p.AnnualUnits.Sub(decimal.NewFromInt(1000)).Abs().GreaterThan(decimal.NewFromInt(5)) || !p.ConversionEstimated ||
		p.AnnualBilled.Sub(decimal.NewFromInt(10500)).Abs().GreaterThan(decimal.NewFromInt(60)) {
		t.Errorf("annual %s m³, %s kWh", p.AnnualUnits, p.AnnualBilled)
	}
}

func TestProjectionMissing(t *testing.T) {
	c := Contract{Kind: KindWater, UnitPriceCt: dec("400")}
	if _, why := Project(c, []Reading{reading("2026-01-01", "1")}, nil, day("2026-02-01")); why != NoProjReadings {
		t.Errorf("one reading: %q", why)
	}
	if _, why := Project(c, []Reading{reading("2026-01-01", "1"), reading("2026-01-05", "2")}, nil, day("2026-02-01")); why != NoProjReadings {
		t.Errorf("short span: %q", why)
	}
	c.UnitPriceCt = nil
	if _, why := Project(c, []Reading{reading("2026-01-01", "1"), reading("2026-02-05", "9")}, nil, day("2026-02-10")); why != NoProjTariff {
		t.Errorf("no tariff: %q", why)
	}
	// A meter change (lower value) starts over.
	xs := usableReadings([]Reading{reading("2025-01-01", "900"), reading("2025-06-01", "950"), reading("2025-07-01", "3"),
		reading("2025-08-01", "40")})
	if len(xs) != 2 || !xs[0].Value.Equal(decimal.NewFromInt(3)) {
		t.Errorf("after the meter change %+v", xs)
	}
}

func TestParseAndCheckBill(t *testing.T) {
	text := `Stromrechnung Jahresabrechnung
Zählernummer 1ESY 0012 3456 78
Abrechnungszeitraum 01.01.2025 bis 31.12.2025
Ihr Verbrauch 2.780 kWh
Kosten gesamt 1.012,60 €
Abzüglich geleistete Abschläge 924,00 €
Nachzahlung 88,60 €`
	f := ParseBill(text)
	if f.PeriodFrom == nil || !f.PeriodFrom.Equal(day("2025-01-01")) || !f.PeriodTo.Equal(day("2025-12-31")) {
		t.Fatalf("period %+v", f)
	}
	if f.Consumption == nil || !f.Consumption.Equal(decimal.NewFromInt(2780)) || f.ConsumptionUnit != UnitKWh {
		t.Errorf("consumption %v", f.Consumption)
	}
	if f.Abschlaege == nil || !f.Abschlaege.Equal(decimal.NewFromInt(924)) || f.Balance == nil ||
		!f.Balance.Equal(decimal.RequireFromString("88.60")) {
		t.Errorf("abschläge %v balance %v", f.Abschlaege, f.Balance)
	}
	g := ParseBill("Abrechnungszeitraum: 01.03.2024 - 28.02.2025\nIhr Guthaben 54,10 €")
	if g.Balance == nil || !g.Balance.Equal(decimal.RequireFromString("-54.10")) {
		t.Errorf("guthaben %v", g.Balance)
	}

	c := Contract{Kind: KindElectricity, Unit: UnitKWh}
	rs := []Reading{reading("2025-01-01", "1000"), reading("2025-07-01", "2400"), reading("2026-01-01", "4500")}
	var paid []MonthPaid
	for m := 1; m <= 12; m++ {
		paid = append(paid, MonthPaid{Month: time.Date(2025, time.Month(m), 1, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(70), Count: 1})
	}
	bc := CheckBill(c, Bill{ID: uuid.New(), Text: text}, rs, paid)
	if bc.Paid == nil || !bc.Paid.Equal(decimal.NewFromInt(840)) || bc.Measured == nil {
		t.Fatalf("check %+v", bc)
	}
	want := map[string]bool{FindAbschlagMismatch: true, FindConsumptionMismatch: true}
	for _, f := range bc.Findings {
		delete(want, f)
	}
	if len(want) != 0 {
		t.Errorf("findings %v (measured %s)", bc.Findings, bc.Measured)
	}
}

// Regression: without an Abschlag the months left are valued at the average paid, not at 0 € (no false
// Nachzahlung); a billing year starting mid-month counts twelve months, not thirteen.
func TestProjectionNoAbschlagAndMidMonth(t *testing.T) {
	c := Contract{Kind: KindElectricity, Unit: UnitKWh, UnitPriceCt: dec("32"), BasePriceYear: dec("120"),
		PeriodStart: ptr(day("2026-01-01"))}
	rs := []Reading{reading("2026-01-01", "10000"), reading("2026-02-01", "10248"), reading("2026-03-15", "10584")}
	paid := []MonthPaid{{Month: day("2026-01-01"), Amount: decimal.NewFromInt(90), Count: 1},
		{Month: day("2026-02-01"), Amount: decimal.NewFromInt(90), Count: 1},
		{Month: day("2026-03-01"), Amount: decimal.NewFromInt(90), Count: 1}}
	p, why := Project(c, rs, paid, day("2026-03-20"))
	if why != "" {
		t.Fatal(why)
	}
	if !p.Abschlaege.Equal(decimal.NewFromInt(1080)) || p.OverThreshold() {
		t.Errorf("no Abschlag: abschläge %s balance %s gap %s", p.Abschlaege, p.Balance, p.GapPct)
	}
	c.Abschlag, c.PeriodStart = dec("90"), ptr(day("2025-10-15"))
	var months []MonthPaid
	for m := day("2025-10-01"); !m.After(day("2026-10-01")); m = m.AddDate(0, 1, 0) {
		months = append(months, MonthPaid{Month: m, Amount: decimal.NewFromInt(90), Count: 1})
	}
	rs = []Reading{reading("2025-10-15", "10000"), reading("2026-10-14", "12922")}
	p, why = Project(c, rs, months, day("2026-10-14"))
	if why != "" {
		t.Fatal(why)
	}
	if p.PaidMonths != 12 || !p.PaidSoFar.Equal(decimal.NewFromInt(1080)) {
		t.Errorf("mid-month year: %d months, %s paid", p.PaidMonths, p.PaidSoFar)
	}
}
