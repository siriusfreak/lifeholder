package tax

import (
	"testing"

	"github.com/shopspring/decimal"
)

func eq(t *testing.T, name string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(dec(want)) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

// A single employee with €50,000 gross in 2025, step by step.
func TestComputeSingleEmployee(t *testing.T) {
	p := mustParams(t, 2025)
	w := employee(ownerID, "50000", "household")
	in := Input{Persons: []PersonInput{{UserID: ownerID, Gross: w.Gross, LohnsteuerPaid: dec("7500"),
		RVEmployee: w.RVEmployee, RVEmployer: w.RVEmployer, KVEmployee: w.KVEmployee, PVEmployee: w.PVEmployee, AVEmployee: w.AVEmployee}}}
	r := Compute(p, in)
	if r.Joint != nil {
		t.Fatal("single person has a joint variant")
	}
	pr := r.Persons[0]
	if !pr.LumpSum {
		t.Error("lump sum should apply without expenses")
	}
	eq(t, "WK", pr.WK, "1230")
	eq(t, "Einkünfte N", pr.EinkuenfteN, "48770")
	eq(t, "Altersvorsorge", pr.Altersvorsorge, "4650")  // 9,300 incl. employer share − tax-free employer 4,650
	eq(t, "sonstige Vorsorge", pr.SonstigeVors, "4812") // 4,075 × 0.96 + 900; AV does not fit the 1,900 cap
	v := r.Separate
	eq(t, "zvE", v.ZvE, "39272") // 48,770 − 4,650 − 4,812 − 36 Sonderausgaben-Pauschbetrag
	eq(t, "ESt", v.ESt, "7089")  // §32a 2025 for 39,272
	eq(t, "Soli", v.Soli, "0")
	eq(t, "Refund", v.Refund, "411") // 7,500 withheld − 7,089
	if r.Best().Kind != AssessSeparate {
		t.Error("best of a single person")
	}
}

func TestCommuteAndHomeoffice(t *testing.T) {
	cases := []struct {
		year         int
		km           string
		office, home int
		taxFree      string
		entfernung   string
		homeoffice   string
		homeDays     int
	}{
		{2025, "30", 100, 0, "0", "980", "0", 0},   // 20 × 0.30 + 10 × 0.38 = 9.80 per day
		{2026, "30", 100, 0, "0", "1140", "0", 0},  // 0.38 from the first km
		{2025, "12.9", 10, 0, "0", "36", "0", 0},   // only full km: 12 × 0.30 × 10
		{2026, "30", 100, 0, "500", "640", "0", 0}, // Deutschlandticket (LStB 17) reduces it
		{2026, "30", 10, 0, "5000", "0", "0", 0},   // never negative
		{2025, "0", 0, 148, "0", "0", "888", 148},  // 148 × 6
		{2025, "0", 0, 250, "0", "0", "1260", 210}, // capped at 210 days
	}
	for _, c := range cases {
		p := mustParams(t, c.year)
		r := personBase(p, PersonInput{Gross: dec("60000"), CommuteKm: dec(c.km), OfficeDays: c.office,
			HomeofficeDays: c.home, TaxFreeCommute: dec(c.taxFree)})
		eq(t, "Entfernung", r.Entfernung, c.entfernung)
		eq(t, "Homeoffice", r.Homeoffice, c.homeoffice)
		if r.HomeofficeDays != c.homeDays {
			t.Errorf("home days %d, want %d", r.HomeofficeDays, c.homeDays)
		}
	}
}

func TestWerbungskosten(t *testing.T) {
	cases := []struct {
		name     string
		year     int
		gross    string
		work     string
		union    string
		wantWK   string
		wantLump bool
	}{
		{"lump sum", 2025, "40000", "300", "0", "1230", true},
		{"itemised", 2025, "40000", "2000", "0", "2000", false},
		{"2025 union fees inside", 2025, "40000", "1000", "300", "1300", false},
		{"2026 union fees on top", 2026, "40000", "1000", "300", "1530", true},
		{"lump sum capped at wage", 2025, "800", "0", "0", "800", true},
		{"no wage, no lump sum", 2025, "0", "500", "0", "0", false},
	}
	for _, c := range cases {
		r := personBase(mustParams(t, c.year), PersonInput{Gross: dec(c.gross), WorkExpenses: dec(c.work), UnionFees: dec(c.union)})
		if !r.WK.Equal(dec(c.wantWK)) || (c.gross != "0" && r.LumpSum != c.wantLump) {
			t.Errorf("%s: WK %s lump %v, want %s %v", c.name, r.WK, r.LumpSum, c.wantWK, c.wantLump)
		}
	}
}

// Splitting: with one earner the joint assessment halves the progression.
func TestJointVsSeparate(t *testing.T) {
	p := mustParams(t, 2025)
	in := Input{Persons: []PersonInput{
		{UserID: ownerID, Gross: dec("81230")}, // Einkünfte 80,000
		{UserID: spouseID},
	}}
	r := Compute(p, in)
	if r.Joint == nil {
		t.Fatal("no joint variant for two persons")
	}
	// Joint zvE: 80,000 − 72 Sonderausgaben-Pauschbetrag (36 × 2).
	eq(t, "joint zvE", r.Joint.ZvE, "79928")
	eq(t, "joint ESt", r.Joint.ESt, p.Tariff.Splitting(dec("79928")).String())
	eq(t, "separate ESt", r.Separate.ESt, p.Tariff.Tax(dec("79964")).String())
	if !r.Joint.Total.LessThan(r.Separate.Total) || r.Best().Kind != AssessJoint {
		t.Errorf("joint %s should beat separate %s", r.Joint.Total, r.Separate.Total)
	}
	if r.Chosen(AssessSeparate).Kind != AssessSeparate || r.Chosen("").Kind != AssessJoint {
		t.Error("Chosen")
	}

	// Equal incomes: splitting gives the same income tax as two Grundtarife.
	in = Input{Persons: []PersonInput{{UserID: ownerID, Gross: dec("41230")}, {UserID: spouseID, Gross: dec("41230")}}}
	r = Compute(p, in)
	eq(t, "equal incomes", r.Joint.ESt, r.Separate.ESt.String())
}

func TestChurchTaxJoint(t *testing.T) {
	p := mustParams(t, 2026)
	// Only the owner is a church member in Bavaria (8 %), and earns everything: her share is 100 %.
	in := Input{Persons: []PersonInput{
		{UserID: ownerID, Gross: dec("81230"), Church: true, State: "BY"},
		{UserID: spouseID},
	}}
	r := Compute(p, in)
	eq(t, "joint KiSt", r.Joint.KiSt, r.Joint.ESt.Mul(dec("0.08")).Round(2).String())
	// Both members (9 %): the whole joint tax.
	in.Persons[1].Church, in.Persons[0].State = true, "BE"
	in.Persons[1].Gross = dec("41230")
	r = Compute(p, in)
	want := r.Joint.ESt.Mul(dec("0.09"))
	if r.Joint.KiSt.Sub(want).Abs().GreaterThan(dec("0.02")) {
		t.Errorf("joint KiSt %s, want ≈ %s", r.Joint.KiSt, want)
	}
}

func TestCapitalIncome(t *testing.T) {
	p := mustParams(t, 2025)
	cases := []struct {
		name          string
		a, b          string
		jointTaxableA string
		jointTaxableB string
		sepTaxableA   string
	}{
		{"pooled allowance", "1800", "200", "0", "0", "800"},
		{"both above", "1500", "1500", "500", "500", "500"},
		{"loss offsets spouse", "-500", "1500", "0", "0", "0"},
		{"loss larger than income", "-3000", "2500", "0", "0", "0"},
	}
	for _, c := range cases {
		in := Input{Persons: []PersonInput{{UserID: ownerID, CapitalIncome: dec(c.a)}, {UserID: spouseID, CapitalIncome: dec(c.b)}}}
		j := allocateAllowance(p, in, true)
		s := allocateAllowance(p, in, false)
		if !j[0].taxable.Equal(dec(c.jointTaxableA)) || !j[1].taxable.Equal(dec(c.jointTaxableB)) || !s[0].taxable.Equal(dec(c.sepTaxableA)) {
			t.Errorf("%s: joint %s/%s separate A %s", c.name, j[0].taxable, j[1].taxable, s[0].taxable)
		}
	}
	// Abgeltungsteuer with church tax 9 %: 25 % / 1.0225 on 1,000, plus Soli and KiSt on it.
	got := capitalTax(p, PersonInput{Church: true, State: "NW"}, dec("1000"))
	eq(t, "KapESt+Soli+KiSt", got, "279.95")
	got = capitalTax(p, PersonInput{}, dec("1000"))
	eq(t, "without church", got, "263.75")
	// Foreign tax is credited.
	got = capitalTax(p, PersonInput{CapitalForeignTax: dec("150")}, dec("1000"))
	eq(t, "with foreign tax", got, "105.5")
	// Church member with foreign tax: (1000 − 4·150) / (4 + 0.09) = 97.80, plus Soli and KiSt.
	got = capitalTax(p, PersonInput{Church: true, State: "NW", CapitalForeignTax: dec("150")}, dec("1000"))
	eq(t, "church and foreign tax", got, "111.98")
}

func TestInputCapitalTakesFundsAfterExemption(t *testing.T) {
	s := snapshot(2025)
	s.Facts.Capital = []BrokerYear{
		// Foreign broker: 100 of equity-fund income, 70 taxable after the 30 % Teilfreistellung.
		{UserID: ownerID, Broker: "IBKR", Foreign: true, Income: dec("200"), FundIncome: dec("100"), FundTaxable: dec("70")},
		// Domestic broker with a certificate: its 1200 already include the funds.
		{UserID: ownerID, Broker: "TR", Income: dec("1200"), FundIncome: dec("400")},
	}
	in := s.Input()
	if got := in.Persons[0].CapitalIncome; !got.Equal(dec("1470")) {
		t.Errorf("capital income = %s, want 1470 (200 + 70 + 1200)", got)
	}
}

func TestGuenstigerpruefung(t *testing.T) {
	p := mustParams(t, 2025)
	// A low income: capital income in the tariff is cheaper than 25 %.
	in := Input{Persons: []PersonInput{{UserID: ownerID, Gross: dec("15000"), CapitalIncome: dec("3000")}}}
	abgeltung := Compute(p, in).Separate.Total
	in.CapitalInTariff = true
	tariff := Compute(p, in).Separate.Total
	if !tariff.LessThan(abgeltung) {
		t.Errorf("in tariff %s should be below Abgeltung %s", tariff, abgeltung)
	}
}

func TestCredit35a(t *testing.T) {
	p := mustParams(t, 2025)
	one := decimal.NewFromInt(1)
	eq(t, "below caps", credit35a(p, dec("1000"), dec("2000"), dec("500"), one), "700")
	eq(t, "capped", credit35a(p, dec("50000"), dec("10000"), dec("5000"), one), "5710")
	eq(t, "half caps (separate)", credit35a(p, dec("50000"), dec("10000"), dec("5000"), half), "2855")

	// The credit cannot make income tax negative.
	in := Input{Persons: []PersonInput{{UserID: ownerID, Gross: dec("14000")}}, Handwerker: dec("6000")}
	r := Compute(p, in)
	if r.Separate.ESt.IsNegative() {
		t.Errorf("negative ESt %s", r.Separate.ESt)
	}
}

func TestVorsorgeCaps(t *testing.T) {
	p := mustParams(t, 2025)
	// Rürup above the cap: only up to 29,344 incl. employer share, minus the employer share.
	r := personBase(p, PersonInput{Gross: dec("100000"), RVEmployee: dec("9000"), RVEmployer: dec("9000"), Ruerup: dec("20000")})
	eq(t, "Altersvorsorge", r.Altersvorsorge, "20344")
	// Without basic health insurance, other insurance counts up to 1,900.
	r = personBase(p, PersonInput{Gross: dec("40000"), OtherInsurance: dec("3000")})
	eq(t, "sonstige", r.SonstigeVors, "1900")
}
