package tax

import (
	"slices"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Veranlagung / Steuerklassen simulator (T23, T27; ARCHITECTURE.md §9.37). It reuses the
// household calculation (Compute: joint vs separate, Günstigerprüfung) and adds an approximation
// of the annual Lohnsteuer per Steuerklasse: the annual wage less the Arbeitnehmer-Pauschbetrag,
// the Sonderausgaben-Pauschbetrag and the Vorsorgepauschale (§39b Abs. 2 Satz 5 EStG) taxed by the
// §32a tariff (I/IV), the Splitting tariff (III) or the Steuerklasse V formula (§39b Abs. 2
// Satz 7), and the Faktorverfahren (§39f). Assumptions, stated in the UI: the whole year's wage is
// paid evenly (no Einmalbezüge), the Vorsorgepauschale is built from the contributions on the
// Lohnsteuerbescheinigung (KV at the reduced rate ≈ 96 % of the employee share, PV in full, RV
// employee share; 2025 at least the Mindestvorsorgepauschale; 2026 plus the AV Teilbetrag within
// 1,900 €), no Freibeträge (§39a), no children, and the tariff is applied to whole euros (the
// official PAP rounds intermediate values; the difference is a few euros a year).

// SimClass is a Steuerklassen combination of the household.
type SimClass string

const (
	SimIIIV   SimClass = "III/V" // first person III, second V
	SimVIII   SimClass = "V/III" // first person V, second III
	SimIVIV   SimClass = "IV/IV" // both IV
	SimFaktor SimClass = "IV_F"  // IV/IV with Faktor (§39f)
	SimIII    SimClass = "III"   // the only earner in III (spouse without wage)
	SimIV     SimClass = "IV"    // the only earner in IV
	SimI      SimClass = "I"     // a single person
)

// WageTax is one person's simulated annual withholding.
type WageTax struct {
	UserID     uuid.UUID
	Class      string
	ZvE        decimal.Decimal // the taxable annual amount of §39b Abs. 2 Satz 5
	Lohnsteuer decimal.Decimal
	Soli       decimal.Decimal
	KiSt       decimal.Decimal
}

// Total is Lohnsteuer + Soli + KiSt.
func (w WageTax) Total() decimal.Decimal { return w.Lohnsteuer.Add(w.Soli).Add(w.KiSt) }

// ClassScenario is one combination's withholding against the final assessment.
type ClassScenario struct {
	Class   SimClass
	Persons []WageTax
	Faktor  *decimal.Decimal // IV_F only
	// Withheld is the year's simulated wage taxes; Final the assessed tax on the same data
	// (Compute, joint for a couple, the Abgeltungsteuer left out); Settlement = Withheld − Final
	// (positive: refund, negative: back-payment).
	Withheld   decimal.Decimal
	Final      decimal.Decimal
	Settlement decimal.Decimal
	// MonthlyNet is the household's monthly wage after the wage taxes (gross / 12 − withheld / 12;
	// social insurance is the same in every combination and left out).
	MonthlyNet decimal.Decimal
	// Mandatory: the combination makes a return compulsory (§46 Abs. 2 Nr. 3a EStG).
	Mandatory bool
}

// Simulation is the simulator's answer for one year in one viewer's scope.
type Simulation struct {
	Year     int
	Joint    *Variant // nil for one person
	Separate Variant
	Best     Assessment
	// Günstigerprüfung (§32d Abs. 6): the total with capital income under the Abgeltungsteuer and in
	// the tariff; TariffBetter when the tariff is cheaper.
	CapitalTaxable decimal.Decimal
	AbgeltungTotal decimal.Decimal
	TariffTotal    decimal.Decimal
	TariffBetter   bool
	Classes        []ClassScenario
	Current        SimClass // "" unknown
	// Obliged: the current classes make the return compulsory; Reasons the codes («classes_v»,
	// «faktor»).
	Obliged bool
	Reasons []string
	Gross   map[uuid.UUID]decimal.Decimal
}

// vorsorgepauschale of one person for the Lohnsteuer (§39b Abs. 2 Satz 5 Nr. 3 EStG), from the
// contributions the year's data shows; rounded up to whole euros as in the PAP.
func vorsorgepauschale(bp BescheidParams, class string, pi PersonInput) decimal.Decimal {
	kv, pv := pi.ownKVPVLStB() // a Firmenzahler's subsidy is no contribution of his (ownKVPV)
	kvpv := kv.Mul(dec("0.96")).Add(pv)
	if bp.MindestVSPRate.Value.IsPositive() && class != "VI" {
		cap := bp.MindestVSPCap.Value
		if class == "III" {
			cap = bp.MindestVSPCapIII.Value
		}
		kvpv = decimal.Max(kvpv, decimal.Min(pi.Gross.Mul(bp.MindestVSPRate.Value), cap))
	}
	if bp.AVCap.Value.IsPositive() {
		kvpv = kvpv.Add(decimal.Max(decimal.Zero, decimal.Min(pi.AVEmployee, bp.AVCap.Value.Sub(kvpv))))
	}
	return pi.RVEmployee.Add(kvpv).Ceil()
}

// lstZvE is the taxable annual amount of §39b Abs. 2 Satz 5: the wage less the Arbeitnehmer- and
// Sonderausgaben-Pauschbetrag (classes I–V) and the Vorsorgepauschale, in whole euros.
func lstZvE(p Params, bp BescheidParams, class string, pi PersonInput) decimal.Decimal {
	x := pi.Gross
	if class != "VI" {
		x = x.Sub(decimal.Min(p.ArbeitnehmerPauschbetrag.Value, pi.Gross)).Sub(p.SonderausgabenPausch.Value)
	}
	x = x.Sub(vorsorgepauschale(bp, class, pi))
	return decimal.Max(decimal.Zero, x).Floor()
}

// stkl5Tax is the Lohnsteuer of Steuerklasse V/VI on the taxable annual amount x (§39b Abs. 2
// Satz 7 EStG, PAP MST5_6): twice the difference of the tariff on 1.25·x and on 0.75·x, at least
// 14 % of x; the part above W1 at most 42 %, above W2 42 %, above W3 45 %.
func stkl5Tax(t Tariff, bp BescheidParams, x decimal.Decimal) decimal.Decimal {
	x = x.Floor()
	minRate := bp.StKl5MinRate.Value
	up := func(zx decimal.Decimal) decimal.Decimal {
		diff := t.Tax(zx.Mul(dec("1.25"))).Sub(t.Tax(zx.Mul(dec("0.75")))).Mul(two)
		return decimal.Max(diff, zx.Mul(minRate).Floor())
	}
	w1, w2, w3 := bp.StKl5W1.Value, bp.StKl5W2.Value, bp.StKl5W3.Value
	if x.GreaterThan(w2) {
		st := up(w2)
		if x.GreaterThan(w3) {
			return st.Add(w3.Sub(w2).Mul(rate42).Floor()).Add(x.Sub(w3).Mul(rate45).Floor())
		}
		return st.Add(x.Sub(w2).Mul(rate42).Floor())
	}
	st := up(x)
	if x.GreaterThan(w1) {
		hoch := up(w1).Add(x.Sub(w1).Mul(rate42).Floor())
		st = decimal.Min(st, hoch)
	}
	return st
}

// AnnualWageTax approximates one person's annual Lohnsteuer, Soli (§3 Abs. 4 SolZG: the
// Freigrenze doubled in class III) and church tax in a Steuerklasse.
func AnnualWageTax(p Params, bp BescheidParams, class string, pi PersonInput) WageTax {
	w := WageTax{UserID: pi.UserID, Class: class}
	if !pi.Gross.IsPositive() {
		return w
	}
	base := class
	if base == "IV_F" {
		base = "IV"
	}
	w.ZvE = lstZvE(p, bp, base, pi)
	switch base {
	case "III":
		w.Lohnsteuer = p.Tariff.Splitting(w.ZvE)
	case "V", "VI":
		w.Lohnsteuer = stkl5Tax(p.Tariff, bp, w.ZvE)
	default:
		w.Lohnsteuer = p.Tariff.Tax(w.ZvE)
	}
	w.Soli, w.KiSt = wageSurcharges(p, base, pi, w.Lohnsteuer)
	return w
}

func wageSurcharges(p Params, class string, pi PersonInput, lst decimal.Decimal) (soli, kist decimal.Decimal) {
	free := p.SoliFreigrenze.Value
	if class == "III" {
		free = free.Mul(two)
	}
	soli = Soli(lst, free)
	if pi.Church {
		kist = lst.Mul(ChurchRate(pi.State)).Round(2)
	}
	return soli, kist
}

// Faktor is §39f Abs. 1: Y (the joint Splitting tax on both taxable annual amounts) over X (the
// sum of both class-IV Lohnsteuer), three decimals without rounding; only a factor below 1 is set.
func Faktor(p Params, bp BescheidParams, a, b PersonInput) (decimal.Decimal, bool) {
	wa, wb := AnnualWageTax(p, bp, "IV", a), AnnualWageTax(p, bp, "IV", b)
	x := wa.Lohnsteuer.Add(wb.Lohnsteuer)
	if !x.IsPositive() {
		return decimal.Zero, false
	}
	y := p.Tariff.Splitting(wa.ZvE.Add(wb.ZvE))
	f := y.Div(x).Truncate(3)
	if !f.LessThan(decimal.NewFromInt(1)) {
		return decimal.Zero, false
	}
	return f, true
}

// scaleContributions moves a person's contributions to another gross wage in proportion to the
// wage below the Beitragsbemessungsgrenzen (RV and AV: BBG RV; KV and PV: BBG KV).
func scaleContributions(bp BescheidParams, pi PersonInput, gross decimal.Decimal) PersonInput {
	old := pi.Gross
	pi.Gross = gross
	scale := func(v, bbg decimal.Decimal) decimal.Decimal {
		base := decimal.Min(old, bbg)
		if !base.IsPositive() || !bbg.IsPositive() {
			return v
		}
		return v.Mul(decimal.Min(gross, bbg)).Div(base).Round(2)
	}
	rv, kv := bp.BBGRV.Value, bp.BBGKV.Value
	pi.RVEmployee, pi.RVEmployer = scale(pi.RVEmployee, rv), scale(pi.RVEmployer, rv)
	pi.AVEmployee = scale(pi.AVEmployee, rv)
	pi.KVEmployee, pi.PVEmployee = scale(pi.KVEmployee, kv), scale(pi.PVEmployee, kv)
	// The part of a Firmenzahler's subsidy (LStB Nr. 24a–c) that sets off his lines 25/26 (ownKVPV)
	// follows them; the part that directly paid premiums take does not depend on the wage.
	if direct := pi.PKVBasis.Add(pi.PPVBasis).Add(pi.GKVBasisSelf); pi.KVSubsidy.GreaterThan(direct) {
		total := direct.Add(scale(pi.KVSubsidy.Sub(direct), kv))
		pi.PVSubsidy = pi.PVSubsidy.Mul(total).Div(pi.KVSubsidy).Round(2)
		pi.KVSubsidy = total
	}
	return pi
}

// Simulate runs the simulator on a calculation input. classes are the persons' current
// Steuerklassen (index-aligned with in.Persons; "" unknown); gross overrides the annual wage of a
// person (contributions scaled, see scaleContributions).
func Simulate(p Params, bp BescheidParams, in Input, classes []string, gross map[uuid.UUID]decimal.Decimal) Simulation {
	in = in.Clone()
	for i, pi := range in.Persons {
		if g, ok := gross[pi.UserID]; ok && g.GreaterThanOrEqual(decimal.Zero) {
			in.Persons[i] = scaleContributions(bp, pi, g)
		}
	}
	sim := Simulation{Year: p.Year, Gross: map[uuid.UUID]decimal.Decimal{}}
	for _, pi := range in.Persons {
		sim.Gross[pi.UserID] = pi.Gross
	}
	res := Compute(p, in)
	sim.Joint, sim.Separate, sim.Best = res.Joint, res.Separate, res.Best().Kind

	// Günstigerprüfung: both totals of the cheaper assessment.
	abg, tar := in.Clone(), in.Clone()
	abg.CapitalInTariff, tar.CapitalInTariff = false, true
	ra, rt := Compute(p, abg), Compute(p, tar)
	for _, pr := range ra.Persons {
		sim.CapitalTaxable = sim.CapitalTaxable.Add(pr.CapitalTaxable)
	}
	sim.AbgeltungTotal, sim.TariffTotal = ra.Best().Total, rt.Best().Total
	sim.TariffBetter = sim.CapitalTaxable.IsPositive() && sim.TariffTotal.LessThan(sim.AbgeltungTotal)

	// The assessed tax on the wage side: the cheaper assessment without the Abgeltungsteuer.
	best := res.Best()
	final := best.Total.Sub(best.CapitalTax)
	var earners []int
	for i, pi := range in.Persons {
		if pi.Gross.IsPositive() {
			earners = append(earners, i)
		}
	}
	scenario := func(c SimClass, cls map[int]string, f *decimal.Decimal) ClassScenario {
		sc := ClassScenario{Class: c, Final: final, Faktor: f}
		var gross decimal.Decimal
		for _, i := range earners {
			pi := in.Persons[i]
			w := AnnualWageTax(p, bp, cls[i], pi)
			if f != nil {
				w.Lohnsteuer = w.Lohnsteuer.Mul(*f).Floor()
				w.Soli, w.KiSt = wageSurcharges(p, "IV", pi, w.Lohnsteuer)
			}
			sc.Persons = append(sc.Persons, w)
			sc.Withheld = sc.Withheld.Add(w.Total())
			gross = gross.Add(pi.Gross)
		}
		sc.Settlement = sc.Withheld.Sub(final).Round(2)
		sc.MonthlyNet = gross.Sub(sc.Withheld).Div(decimal.NewFromInt(12)).Round(2)
		sc.Mandatory = c == SimIIIV || c == SimVIII || c == SimFaktor
		return sc
	}
	switch {
	case in.couple() && len(earners) == 2:
		a, b := earners[0], earners[1]
		sim.Classes = append(sim.Classes,
			scenario(SimIVIV, map[int]string{a: "IV", b: "IV"}, nil),
			scenario(SimIIIV, map[int]string{a: "III", b: "V"}, nil),
			scenario(SimVIII, map[int]string{a: "V", b: "III"}, nil))
		if f, ok := Faktor(p, bp, in.Persons[a], in.Persons[b]); ok {
			sim.Classes = append(sim.Classes, scenario(SimFaktor, map[int]string{a: "IV", b: "IV"}, &f))
		}
	case in.couple() && len(earners) == 1:
		a := earners[0]
		sim.Classes = append(sim.Classes,
			scenario(SimIII, map[int]string{a: "III"}, nil),
			scenario(SimIV, map[int]string{a: "IV"}, nil))
	case len(in.Persons) == 1 && len(earners) == 1:
		sim.Classes = append(sim.Classes, scenario(SimI, map[int]string{earners[0]: "I"}, nil))
	}
	sim.Current = currentClass(classes, earners, len(in.Persons))
	if len(earners) == 2 {
		for _, c := range classes {
			switch c {
			case "V", "VI":
				if !slices.Contains(sim.Reasons, "classes_v") {
					sim.Reasons = append(sim.Reasons, "classes_v")
				}
			case "IV_F":
				if !slices.Contains(sim.Reasons, "faktor") {
					sim.Reasons = append(sim.Reasons, "faktor")
				}
			}
		}
	}
	sim.Obliged = len(sim.Reasons) > 0
	return sim
}

func currentClass(classes []string, earners []int, persons int) SimClass {
	get := func(i int) string {
		if i < len(classes) {
			return classes[i]
		}
		return ""
	}
	switch {
	case persons == 2 && len(earners) == 2:
		a, b := get(earners[0]), get(earners[1])
		switch {
		case a == "III" && b == "V":
			return SimIIIV
		case a == "V" && b == "III":
			return SimVIII
		case a == "IV_F" || b == "IV_F":
			return SimFaktor
		case a == "IV" && b == "IV":
			return SimIVIV
		}
	case persons == 2 && len(earners) == 1:
		switch get(earners[0]) {
		case "III":
			return SimIII
		case "IV", "IV_F":
			return SimIV
		}
	case persons == 1 && len(earners) == 1:
		if get(earners[0]) == "I" {
			return SimI
		}
	}
	return ""
}

// Scenario returns the scenario of a class combination.
func (s Simulation) Scenario(c SimClass) (ClassScenario, bool) {
	for _, sc := range s.Classes {
		if sc.Class == c {
			return sc, true
		}
	}
	return ClassScenario{}, false
}
