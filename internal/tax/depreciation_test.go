package tax

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestDepreciationMethod(t *testing.T) {
	gwg := dec("800")
	one := dec("1")
	cases := []struct {
		name   string
		in     DeprInput
		method string
		life   int
	}{
		{"799 net is GWG", DeprInput{Category: LineArbeitsmittel, Subcategory: "tools", AmountEUR: dec("950.81")}, DeprGWG, 0},
		{"952.00 gross = 800.00 net is GWG", DeprInput{Category: LineArbeitsmittel, Subcategory: "furniture", AmountEUR: dec("952.00")}, DeprGWG, 0},
		{"952.01 is linear furniture", DeprInput{Category: LineArbeitsmittel, Subcategory: "furniture", AmountEUR: dec("952.01")}, DeprLinear, 156},
		{"MacBook one-year rule", DeprInput{Category: LineArbeitsmittel, Subcategory: "computer", AmountEUR: dec("2499")}, DeprOneYear, 0},
		{"cloud recurring is immediate", DeprInput{Category: LineArbeitsmittel, Subcategory: "software_cloud", AmountEUR: dec("7.00"), Recurring: true}, DeprImmediate, 0},
		{"bought cloud credit one-year", DeprInput{Category: LineArbeitsmittel, Subcategory: "software_cloud", AmountEUR: dec("120")}, DeprOneYear, 0},
		{"smartphone linear 60", DeprInput{Category: LineArbeitsmittel, Subcategory: "phone", AmountEUR: dec("1099")}, DeprLinear, 60},
		{"qty 2 × 500 net each GWG", DeprInput{Category: LineArbeitsmittel, Subcategory: "furniture", AmountEUR: dec("1190"), Qty: &[]decimal.Decimal{dec("2")}[0]}, DeprGWG, 0},
		{"literature 856 at 7 % is GWG", DeprInput{Category: LineArbeitsmittel, Subcategory: "literature", AmountEUR: dec("856")}, DeprGWG, 0},
		{"literature 857 at 7 % linear", DeprInput{Category: LineArbeitsmittel, Subcategory: "literature", AmountEUR: dec("857")}, DeprLinear, 84},
		{"course immediate", DeprInput{Category: LineFortbildung, Subcategory: "course", AmountEUR: dec("2000")}, DeprImmediate, 0},
		{"user override", DeprInput{Category: LineArbeitsmittel, Subcategory: "computer", AmountEUR: dec("2499"), Override: DeprLinear,
			UsefulLife: &[]int{36}[0]}, DeprLinear, 36},
		{"foreign without VAT", DeprInput{Category: LineArbeitsmittel, Subcategory: "tools", AmountEUR: dec("850"), NoVAT: true}, DeprLinear, 96},
		{"document VAT rate wins", DeprInput{Category: LineArbeitsmittel, Subcategory: "tools", AmountEUR: dec("850"), VATRate: ptr(dec("0.07"))}, DeprGWG, 0},
	}
	for _, c := range cases {
		c.in.WorkShare = one
		m, life := DepreciationMethod(c.in, gwg)
		if m != c.method || life != c.life {
			t.Errorf("%s: %s/%d, want %s/%d (unit net %s)", c.name, m, life, c.method, c.life, c.in.UnitNet())
		}
	}
}

func TestDeductibleYears(t *testing.T) {
	gwg := dec("800")
	// MacBook at 50 %: full in the acquisition year.
	mac := DeprInput{Category: LineArbeitsmittel, Subcategory: "computer", AmountEUR: dec("2499"), WorkShare: dec("0.5"),
		PaidOn: day(2025, 3, 1), AcquiredOn: day(2025, 3, 3)}
	m, life := DepreciationMethod(mac, gwg)
	if got := DeductibleInYear(mac, m, life, 2025); !got.Equal(dec("1249.50")) {
		t.Errorf("MacBook 2025 = %s", got)
	}
	// Ordered and paid 2025-12-29, delivered 2026-01-03: tax year 2026, year boundary.
	late := mac
	late.PaidOn, late.AcquiredOn = day(2025, 12, 29), day(2026, 1, 3)
	if y := LineTaxYear(m, late.PaidOn, late.AcquiredOn); y != 2026 || !YearBoundary(late.PaidOn, late.AcquiredOn) {
		t.Errorf("late MacBook year %d", y)
	}
	if !DeductibleInYear(late, m, life, 2025).IsZero() || !DeductibleInYear(late, m, life, 2026).Equal(dec("1249.50")) {
		t.Error("late MacBook must count in 2026 only")
	}
	// Udemy paid 2025-12-29: immediate, payment year.
	if y := LineTaxYear(DeprImmediate, day(2025, 12, 29), day(2026, 1, 2)); y != 2025 {
		t.Errorf("course year %d", y)
	}
	// Chair 1,190 € gross (1,000 net), 2025-09-15, 13 years.
	chair := DeprInput{Category: LineArbeitsmittel, Subcategory: "furniture", AmountEUR: dec("1190"), WorkShare: dec("1"),
		PaidOn: day(2025, 9, 15), AcquiredOn: day(2025, 9, 15)}
	m, life = DepreciationMethod(chair, gwg)
	if m != DeprLinear || life != 156 {
		t.Fatalf("chair %s %d", m, life)
	}
	if got := DeductibleInYear(chair, m, life, 2025); !got.Equal(dec("30.51")) {
		t.Errorf("chair 2025 = %s", got)
	}
	if got := DeductibleInYear(chair, m, life, 2026); !got.Equal(dec("91.54")) {
		t.Errorf("chair 2026 = %s", got)
	}
	sched := AfASchedule(chair.AmountEUR, chair.WorkShare, chair.AcquiredOn, life, nil)
	sum := decimal.Zero
	last := 0
	for y, v := range sched {
		sum = sum.Add(v)
		last = max(last, y)
	}
	if !sum.Equal(dec("1190")) || last != 2038 {
		t.Errorf("chair schedule sums to %s, ends %d", sum, last)
	}
	// Smartphone 1,099 € in September: 4/60 in year one.
	phone := DeprInput{Category: LineArbeitsmittel, Subcategory: "phone", AmountEUR: dec("1099"), WorkShare: dec("1"),
		AcquiredOn: day(2025, 9, 2), PaidOn: day(2025, 9, 2)}
	m, life = DepreciationMethod(phone, gwg)
	if got := DeductibleInYear(phone, m, life, 2025); !got.Equal(dec("73.27")) {
		t.Errorf("phone 2025 = %s", got)
	}
	// A refund of 50 % before acceptance halves the base (the caller passes the net amount).
	half := mac
	half.AmountEUR = dec("1249.50")
	if got := DeductibleInYear(half, DeprOneYear, 0, 2025); !got.Equal(dec("624.75")) {
		t.Errorf("half refunded = %s", got)
	}
	// Disposal in year 3: the remaining book value; nothing after.
	disposed := day(2027, 6, 1)
	chair.DisposedOn = &disposed
	s := AfASchedule(chair.AmountEUR, chair.WorkShare, chair.AcquiredOn, 156, chair.DisposedOn)
	if !s[2027].Equal(dec("1190").Sub(dec("30.51")).Sub(dec("91.54"))) || len(s) != 3 {
		t.Errorf("disposal schedule %v", s)
	}
	// A full refund in year 2 disposes the asset: no negative item, the rest goes in that year.
	refund := day(2026, 2, 1)
	s = AfASchedule(dec("1190"), dec("1"), day(2025, 9, 15), 156, &refund)
	for _, v := range s {
		if v.IsNegative() {
			t.Error("a disposal never makes a negative instalment")
		}
	}
}

func TestDefaultWorkShare(t *testing.T) {
	if s, confirm := DefaultWorkShare("computer"); !s.Equal(dec("0.5")) || confirm {
		t.Error("computer 0.5")
	}
	if s, confirm := DefaultWorkShare("peripheral"); !s.Equal(dec("1")) || !confirm {
		t.Error("peripheral 1 with confirmation")
	}
	if !EffectiveWorkShare(dec("0.92")).Equal(dec("1")) || !EffectiveWorkShare(dec("0.5")).Equal(dec("0.5")) {
		t.Error("10 % rule")
	}
}
