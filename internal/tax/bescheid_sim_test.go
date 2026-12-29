package tax

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func simParams(t *testing.T, y int) (Params, BescheidParams) {
	t.Helper()
	p, ok := ParamsFor(y)
	bp, ok2 := BescheidParamsFor(y)
	if !ok || !ok2 {
		t.Fatalf("no parameters for %d", y)
	}
	return p, bp
}

// Worked examples of §39b Abs. 2 Satz 7 EStG (Steuerklasse V), computed by hand from the §32a
// tariff of the year.
func TestStKl5Tax(t *testing.T) {
	p, bp := simParams(t, 2025)
	cases := []struct {
		x, want string
		why     string
	}{
		// 2·(T(12,500) − T(7,500)) = 2·(58 − 0) = 116 < 14 % · 10,000 = 1,400: the minimum applies.
		{"10000", "1400", "14 % minimum"},
		// x above W1 (13,785) and below W2: min(up(30,000) = 2·(T(37,500) − T(22,500)) = 8,522,
		// up(13,785) + 42 % · (30,000 − 13,785)) = 8,522.
		{"30000", "8522", "between W1 and W2"},
	}
	for _, c := range cases {
		if got := stkl5Tax(p.Tariff, bp, d(c.x)); !got.Equal(d(c.want)) {
			t.Errorf("%s (%s): got %s want %s", c.x, c.why, got, c.want)
		}
	}
	// Above W2 every further euro costs 42 %, above W3 (222,260) 45 %.
	if got := stkl5Tax(p.Tariff, bp, d("100100")).Sub(stkl5Tax(p.Tariff, bp, d("100000"))); !got.Equal(d("42")) {
		t.Errorf("42 %% zone: %s", got)
	}
	if got := stkl5Tax(p.Tariff, bp, d("300100")).Sub(stkl5Tax(p.Tariff, bp, d("300000"))); !got.Equal(d("45")) {
		t.Errorf("45 %% zone: %s", got)
	}
}

// Worked example, class I/IV 2026: 60,000 € wage, RV 5,580, KV 4,500, PV 1,080 €.
// Vorsorgepauschale = 5,580 + 0.96·4,500 + 1,080 = 10,980 (no AV Teilbetrag: KV+PV already exceed
// 1,900 €); zvE = 60,000 − 1,230 − 36 − 10,980 = 47,754; §32a 2026 zone 3:
// z = (47,754 − 17,799)/10,000 = 2.9955; (173.10·z + 2,397)·z + 1,034.87 = 9,768.31 → 9,768 €.
func TestAnnualWageTaxClassIV(t *testing.T) {
	p, bp := simParams(t, 2026)
	pi := PersonInput{UserID: uuid.New(), Gross: d("60000"), RVEmployee: d("5580"), KVEmployee: d("4500"),
		PVEmployee: d("1080"), AVEmployee: d("780")}
	w := AnnualWageTax(p, bp, "IV", pi)
	if !w.ZvE.Equal(d("47754")) || !w.Lohnsteuer.Equal(d("9768")) {
		t.Fatalf("zvE %s LSt %s", w.ZvE, w.Lohnsteuer)
	}
	if !w.Soli.IsZero() || !w.KiSt.IsZero() {
		t.Errorf("Soli %s KiSt %s: below the Freigrenze, no church", w.Soli, w.KiSt)
	}
	// Class III: Splitting on the same zvE (2 × T(23,877)).
	if w3 := AnnualWageTax(p, bp, "III", pi); !w3.Lohnsteuer.Equal(p.Tariff.Splitting(d("47754"))) {
		t.Errorf("III: %s", w3.Lohnsteuer)
	}
	// Church member in Berlin: 9 %.
	pi.Church, pi.State = true, "BE"
	if w := AnnualWageTax(p, bp, "IV", pi); !w.KiSt.Equal(d("879.12")) {
		t.Errorf("KiSt %s", w.KiSt)
	}
}

// 2025 still has the Mindestvorsorgepauschale (12 % of the wage, at most 1,900 € / 3,000 € in III):
// a privately insured person without KV on the LStB gets it.
func TestVorsorgepauschaleMindest(t *testing.T) {
	_, bp25 := simParams(t, 2025)
	_, bp26 := simParams(t, 2026)
	pi := PersonInput{Gross: d("50000"), RVEmployee: d("4650")}
	if got := vorsorgepauschale(bp25, "IV", pi); !got.Equal(d("6550")) {
		t.Errorf("2025 IV: %s", got)
	}
	if got := vorsorgepauschale(bp25, "III", pi); !got.Equal(d("7650")) {
		t.Errorf("2025 III: %s", got)
	}
	if got := vorsorgepauschale(bp26, "IV", pi); !got.Equal(d("4650")) {
		t.Errorf("2026 (no minimum any more): %s", got)
	}
	// 2026: the AV Teilbetrag counts while KV + PV + AV stay within 1,900 €.
	pi.KVEmployee, pi.PVEmployee, pi.AVEmployee = d("1000"), d("300"), d("800")
	if got := vorsorgepauschale(bp26, "IV", pi); !got.Equal(d("6550")) { // 4,650 + 960 + 300 + 640
		t.Errorf("2026 AV cap: %s", got)
	}
}

func TestFaktorAndSimulation(t *testing.T) {
	p, bp := simParams(t, 2026)
	a := PersonInput{UserID: uuid.New(), Gross: d("80000"), RVEmployee: d("7440"), RVEmployer: d("7440"),
		KVEmployee: d("5089"), PVEmployee: d("1255"), AVEmployee: d("1040")}
	b := PersonInput{UserID: uuid.New(), Gross: d("30000"), RVEmployee: d("2790"), RVEmployer: d("2790"),
		KVEmployee: d("2190"), PVEmployee: d("540"), AVEmployee: d("390")}
	f, ok := Faktor(p, bp, a, b)
	if !ok || !f.LessThan(decimal.NewFromInt(1)) || f.Exponent() < -3 {
		t.Fatalf("faktor %s %v", f, ok)
	}
	// Y / X by hand: Y = Splitting(zvE_a + zvE_b), X = LSt IV a + LSt IV b.
	wa, wb := AnnualWageTax(p, bp, "IV", a), AnnualWageTax(p, bp, "IV", b)
	y := p.Tariff.Splitting(wa.ZvE.Add(wb.ZvE))
	if want := y.Div(wa.Lohnsteuer.Add(wb.Lohnsteuer)).Truncate(3); !f.Equal(want) {
		t.Errorf("faktor %s want %s", f, want)
	}

	sim := Simulate(p, bp, Input{Persons: []PersonInput{a, b}}, []string{"III", "V"}, nil)
	if sim.Current != SimIIIV || !sim.Obliged || sim.Joint == nil || sim.Best != AssessJoint {
		t.Fatalf("current %s obliged %v best %s", sim.Current, sim.Obliged, sim.Best)
	}
	iv, _ := sim.Scenario(SimIVIV)
	iiiv, _ := sim.Scenario(SimIIIV)
	viii, _ := sim.Scenario(SimVIII)
	fk, okF := sim.Scenario(SimFaktor)
	if !okF {
		t.Fatal("no Faktor scenario")
	}
	// Every combination ends in the same assessed tax; only the withholding differs.
	if !iv.Final.Equal(iiiv.Final) || !iv.Final.Equal(fk.Final) {
		t.Error("final tax differs between combinations")
	}
	// III for the higher earner withholds least; V/III (the lower earner in III) is worst.
	if !iiiv.Withheld.LessThan(iv.Withheld) || !viii.Withheld.GreaterThan(iiiv.Withheld) {
		t.Errorf("withheld IV/IV %s III/V %s V/III %s", iv.Withheld, iiiv.Withheld, viii.Withheld)
	}
	// The Faktor withholds about the joint tax: its settlement is closest to zero.
	if fk.Settlement.Abs().GreaterThan(iv.Settlement.Abs()) {
		t.Errorf("Faktor settlement %s vs IV/IV %s", fk.Settlement, iv.Settlement)
	}
	if !fk.Mandatory || !iiiv.Mandatory || iv.Mandatory {
		t.Error("mandatory filing flags (§46 Abs. 2 Nr. 3a)")
	}
	// A gross override scales the contributions (below the BBG proportionally).
	sim2 := Simulate(p, bp, Input{Persons: []PersonInput{a, b}}, nil, map[uuid.UUID]decimal.Decimal{b.UserID: d("60000")})
	if !sim2.Gross[b.UserID].Equal(d("60000")) || sim2.Current != "" || sim2.Obliged {
		t.Errorf("override: %v current %q", sim2.Gross, sim2.Current)
	}
}

// Günstigerprüfung (§32d Abs. 6): with a low personal rate the tariff is cheaper than 25 %.
func TestSimulationGuenstiger(t *testing.T) {
	p, bp := simParams(t, 2026)
	low := PersonInput{UserID: uuid.New(), Gross: d("16000"), RVEmployee: d("1488"), KVEmployee: d("1170"),
		PVEmployee: d("288"), CapitalIncome: d("3000")}
	sim := Simulate(p, bp, Input{Persons: []PersonInput{low}}, []string{"I"}, nil)
	if !sim.TariffBetter || !sim.TariffTotal.LessThan(sim.AbgeltungTotal) || sim.Joint != nil {
		t.Errorf("tariff %s abgeltung %s better %v", sim.TariffTotal, sim.AbgeltungTotal, sim.TariffBetter)
	}
	if sim.Current != SimI || len(sim.Classes) != 1 {
		t.Errorf("single: %s %d", sim.Current, len(sim.Classes))
	}
}
