package tax

import (
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The deterministic household calculation (ARCHITECTURE.md §1 "deterministic money"): employment
// income (Anlage N) with Werbungskosten, capital income under the Abgeltungsteuer or in the tariff
// (Günstigerprüfung), Vorsorgeaufwand, Sonderausgaben and the §35a credit, assessed jointly
// (Splitting) and separately (§26a). It is an estimate for self-help, not an assessment: children,
// Progressionsvorbehalt, other income types, the KAP-INV partial
// exemption and foreign-tax treaty caps are not modelled, and the UI says so.

// PersonInput is one spouse's data for a year.
type PersonInput struct {
	UserID uuid.UUID
	Church bool
	State  string

	Gross          decimal.Decimal
	LohnsteuerPaid decimal.Decimal
	SoliPaid       decimal.Decimal
	KiStPaid       decimal.Decimal
	RVEmployee     decimal.Decimal
	RVEmployer     decimal.Decimal
	KVEmployee     decimal.Decimal
	PVEmployee     decimal.Decimal
	AVEmployee     decimal.Decimal
	TaxFreeCommute decimal.Decimal
	// KVSubsidy is the tax-free employer subsidy to KV/PV (LStB Nr. 24a–c): it reduces directly paid
	// premiums first, the rest a Firmenzahler's Nr. 25/26 (ownKVPV). PVSubsidy is the part of it
	// that is Nr. 24c (PV).
	KVSubsidy decimal.Decimal
	PVSubsidy decimal.Decimal

	// FlatTaxedCommute is LStB line 18 (pauschal 15 %); with line 17 it reduces the Entfernungspauschale.
	FlatTaxedCommute decimal.Decimal

	OfficeDays     int
	HomeofficeDays int
	CommuteKm      decimal.Decimal
	// TransitCost is what the person paid for public-transport passes in the year (commute.go): it
	// replaces the Entfernungspauschale when higher (§9 Abs. 2 S. 2 EStG), only with office days,
	// and never when the person chose CommutePauschale.
	TransitCost decimal.Decimal
	// CommuteMode is the person's choice (Person.CommuteMode); "" is CommuteAuto.
	CommuteMode CommuteMode
	// TransitOfficeDays are the office days in months a counted pass covers: public-transport days,
	// whose Entfernungspauschale is capped at 4 500 € a year. The other office days are taken as
	// car days (no cap); R010.car_only says so when that matters.
	TransitOfficeDays int
	// Arbeitszimmer is the häusliches Arbeitszimmer deduction (actual costs or the pro-rata
	// Jahrespauschale, §4 Abs. 5 S. 1 Nr. 6b EStG; arbeitszimmer_calc.go). ArbeitszimmerDays are
	// the home-office days in its months: they earn no Tagespauschale (Nr. 6c S. 3, BMF Rn. 39).
	Arbeitszimmer     decimal.Decimal
	ArbeitszimmerDays int

	// Confirmed items.
	WorkExpenses   decimal.Decimal // Arbeitsmittel, Fortbildung, other Werbungskosten
	UnionFees      decimal.Decimal
	Ruerup         decimal.Decimal
	OtherInsurance decimal.Decimal // Kz 501–504 (old capital policies already at 88 %)
	Donations      decimal.Decimal
	// Basis KV/PV paid directly (confirmed insurance items): private basic cover, private
	// Pflege-Pflicht, voluntary GKV/PV not on the LStB, and refunds received in the year.
	PKVBasis     decimal.Decimal
	PPVBasis     decimal.Decimal
	GKVBasisSelf decimal.Decimal
	KVRefund     decimal.Decimal
	// KVZusatz is Kz 338/354: Zusatz- and Pflegezusatz cover, travel health insurance.
	KVZusatz decimal.Decimal

	// Capital income (net after loss offsetting at the brokers) and what was withheld on it.
	CapitalIncome     decimal.Decimal
	CapitalForeignTax decimal.Decimal
	CapitalKapESt     decimal.Decimal
	CapitalSoli       decimal.Decimal
	CapitalKiSt       decimal.Decimal

	// Unterhalt is the §33a Abs. 1 amount this person bore (an accepted ag.unterhalt item),
	// deducted from the Gesamtbetrag der Einkünfte (unterhalt_calc.go).
	Unterhalt decimal.Decimal
	// Außergewöhnliche Belastungen of this person (medical.go, §9.36): Krankheitskosten net of
	// reimbursements (confirmed agb.krankheit items) and the Pflege-Pauschbetrag (agb.pflege).
	Krankheit decimal.Decimal
	Pflege    decimal.Decimal
}

// Input is a household year.
type Input struct {
	Persons []PersonInput // the year's taxpayers (units.go: who files together is Unit's)
	// Unit is the year's tax unit (ADR 0006 §4); the zero value, or a unit that does not name exactly
	// Persons (a what-if that added a person), is the unit of the persons alone (Input.unit).
	Unit Unit
	// Household items (labour cost for §35a; donations of both).
	Donations    decimal.Decimal
	Haushaltsnah decimal.Decimal
	Handwerker   decimal.Decimal
	Minijob      decimal.Decimal
	// CapitalInTariff applies the Günstigerprüfung (§32d Abs. 6): capital income in the tariff.
	CapitalInTariff bool
	// Unterhalt is a §33a amount without a person (half each when assessed separately, §26a Abs. 2).
	Unterhalt decimal.Decimal
	// Krankheit are household Krankheitskosten without a person (half each when separate).
	Krankheit decimal.Decimal
}

// Clone copies the input so a scenario can change it without touching the original.
func (in Input) Clone() Input {
	out := in
	out.Persons = append([]PersonInput(nil), in.Persons...)
	return out
}

// PersonResult is the per-person part of the calculation that does not depend on the assessment.
type PersonResult struct {
	UserID     uuid.UUID
	Entfernung decimal.Decimal
	// Transit: the actual public-transport costs beat the Entfernungspauschale (Entfernung holds them).
	Transit bool
	// Pauschale is the year's Entfernungspauschale before the comparison with the pass costs and
	// before the employer's payments; Cut is what the 4 500 € cap took from its public-transport
	// days. CarOnly is the part above the cap that holds only for car days (days without a pass).
	Pauschale      decimal.Decimal
	Cut            decimal.Decimal
	CarOnly        decimal.Decimal
	Homeoffice     decimal.Decimal
	HomeofficeDays int // after the 210-day cap
	Arbeitszimmer  decimal.Decimal
	WKActual       decimal.Decimal
	WK             decimal.Decimal
	LumpSum        bool // the Arbeitnehmer-Pauschbetrag is higher than the actual costs
	EinkuenfteN    decimal.Decimal
	Altersvorsorge decimal.Decimal
	SonstigeVors   decimal.Decimal // deductible when assessed alone (per-person cap)
	// The Höchstbetrag inputs (§10 Abs. 4): Basis KV/PV, other insurance and the person's cap.
	VorsBasis decimal.Decimal
	VorsOther decimal.Decimal
	VorsCap   decimal.Decimal
	// KVSubsidyEstimate is the employer subsidy assumed because the LStB shows none (vorsorgeInputs).
	KVSubsidyEstimate decimal.Decimal
	CapitalTaxable    decimal.Decimal // after the Sparer-Pauschbetrag (joint pool in joint variant)
	AllowanceLeft     decimal.Decimal
}

// PersonTax is one person's tax inside a variant (for joint: KiSt share only).
type PersonTax struct {
	UserID       uuid.UUID
	ZvE          decimal.Decimal
	ESt          decimal.Decimal
	Soli         decimal.Decimal
	KiSt         decimal.Decimal
	MarginalRate decimal.Decimal
	// CapitalTax is the Abgeltungsteuer (incl. Soli, KiSt) the estimate assesses on the person's
	// capital income, CapitalWithheld what the banks withheld on it. CapitalReview: the estimate
	// refunds part of the withholding, which the Finanzamt re-assesses only on request (§32d Abs. 4
	// EStG, Anlage KAP Zeile 5, Kz 202/402; the Günstigerprüfung of Zeile 4 includes it). The sheet
	// requests it whenever this is set, so no refund is counted that the return does not ask for.
	CapitalTax      decimal.Decimal
	CapitalWithheld decimal.Decimal
	CapitalReview   bool
}

// capitalPart fills a person's capital figures of a variant.
func (pt *PersonTax) capitalPart(pi PersonInput, capTax decimal.Decimal) {
	pt.CapitalTax = capTax
	pt.CapitalWithheld = capitalWithheld(pi)
	pt.CapitalReview = pt.CapitalWithheld.GreaterThan(capTax)
}

func capitalWithheld(pi PersonInput) decimal.Decimal {
	return pi.CapitalKapESt.Add(pi.CapitalSoli).Add(pi.CapitalKiSt).Round(2)
}

// capitalAssessed is the capital tax a variant counts for a person: the Abgeltungsteuer on the
// taxable amount, but the withholding where it is less than a euro above that — rounding between
// the bank's and the estimate's figures is no refund worth an Anlage KAP request (CapitalReview).
func capitalAssessed(pi PersonInput, capTax decimal.Decimal) decimal.Decimal {
	if w := capitalWithheld(pi); w.GreaterThan(capTax) && w.Sub(capTax).LessThan(decimal.NewFromInt(1)) {
		return w
	}
	return capTax
}

// Assessment is joint (Zusammenveranlagung) or separate (Einzelveranlagung).
type Assessment string

const (
	AssessJoint    Assessment = "joint"
	AssessSeparate Assessment = "separate"
)

// Variant is one assessment's outcome.
type Variant struct {
	Kind         Assessment
	ZvE          decimal.Decimal
	ESt          decimal.Decimal // after the §35a credit
	Credit35a    decimal.Decimal
	Soli         decimal.Decimal
	KiSt         decimal.Decimal
	CapitalTax   decimal.Decimal // Abgeltungsteuer incl. Soli and KiSt (0 with CapitalInTariff)
	Total        decimal.Decimal
	Withheld     decimal.Decimal
	Refund       decimal.Decimal // positive: refund; negative: back-payment
	MarginalRate decimal.Decimal // of the higher earner (separate) or the couple (joint)
	PerPerson    []PersonTax
	Vorsorge     VorsorgeBreakdown
	// Altersvorsorge is the §10 Abs. 3 EStG pool of the variant (one person each when separate,
	// the doubled Höchstbetrag of the couple when joint).
	Altersvorsorge AltersvorsorgeBreakdown
	AGB            AGBBreakdown // außergewöhnliche Belastungen (§§33, 33b; medical.go)
}

// AltersvorsorgeBreakdown is the Basisversorgung of a variant (§10 Abs. 1 Nr. 2, Abs. 3 EStG):
// statutory pension contributions (GRV, employee + employer share) and Basisrente (Rürup) count up
// to the Höchstbetrag, the tax-free employer share is then taken off (§10 Abs. 3 S. 5). Joint
// assessment doubles the Höchstbetrag for the couple (S. 2): a spouse without own GRV leaves the
// whole own share to the pool. Room is what Rürup could still add below the cap (zero when used up).
type AltersvorsorgeBreakdown struct {
	Cap        decimal.Decimal
	Statutory  decimal.Decimal // GRV employee + employer share
	Employer   decimal.Decimal // the tax-free employer share (taken off after the cap)
	Ruerup     decimal.Decimal
	Deductible decimal.Decimal
	Room       decimal.Decimal
}

// altersvorsorgePool applies one Höchstbetrag to the contributions of persons (one person
// separately, both spouses jointly).
func altersvorsorgePool(cap decimal.Decimal, persons ...PersonInput) AltersvorsorgeBreakdown {
	a := AltersvorsorgeBreakdown{Cap: cap}
	for _, pi := range persons {
		a.Statutory = a.Statutory.Add(pi.RVEmployee).Add(pi.RVEmployer)
		a.Employer = a.Employer.Add(pi.RVEmployer)
		a.Ruerup = a.Ruerup.Add(pi.Ruerup)
	}
	total := a.Statutory.Add(a.Ruerup)
	a.Deductible = decimal.Max(decimal.Zero, decimal.Min(total, cap).Sub(a.Employer))
	a.Room = decimal.Max(decimal.Zero, cap.Sub(total))
	return a
}

func (a AltersvorsorgeBreakdown) add(b AltersvorsorgeBreakdown) AltersvorsorgeBreakdown {
	return AltersvorsorgeBreakdown{Cap: a.Cap.Add(b.Cap), Statutory: a.Statutory.Add(b.Statutory),
		Employer: a.Employer.Add(b.Employer), Ruerup: a.Ruerup.Add(b.Ruerup),
		Deductible: a.Deductible.Add(b.Deductible), Room: a.Room.Add(b.Room)}
}

// VorsorgeBreakdown is the sonstige Vorsorge Höchstbetrag of a variant: Basis KV/PV always counts,
// other insurance only up to the cap (§10 Abs. 4). Absorbed: Basis alone reaches the cap, so no
// other insurance changes the tax.
type VorsorgeBreakdown struct {
	Basis      decimal.Decimal
	Other      decimal.Decimal
	Cap        decimal.Decimal
	Deductible decimal.Decimal
	Absorbed   bool
	Headroom   decimal.Decimal
}

// Result is the calculation of a household year.
type Result struct {
	Persons  []PersonResult
	Joint    *Variant // nil for a single person
	Separate Variant
}

// Best returns the cheaper variant (joint on a tie, as the Finanzamt defaults to it).
func (r Result) Best() Variant {
	if r.Joint != nil && r.Joint.Total.LessThanOrEqual(r.Separate.Total) {
		return *r.Joint
	}
	return r.Separate
}

// Chosen returns the variant for an assessment choice ("" or unknown = best).
func (r Result) Chosen(a Assessment) Variant {
	switch {
	case a == AssessJoint && r.Joint != nil:
		return *r.Joint
	case a == AssessSeparate:
		return r.Separate
	}
	return r.Best()
}

// Compute runs the household calculation for p's year.
func Compute(p Params, in Input) Result {
	res := Result{Persons: make([]PersonResult, len(in.Persons))}
	for i, pi := range in.Persons {
		res.Persons[i] = personBase(p, pi)
	}
	sep := separate(p, in, res.Persons)
	res.Separate = sep
	if in.couple() { // a de:couple unit files together (units.go)
		j := joint(p, in, res.Persons)
		res.Joint = &j
	}
	// The per-person capital figures shown are those of the best variant's allowance split.
	alloc := allocateAllowance(p, in, res.Joint != nil && res.Best().Kind == AssessJoint)
	for i := range res.Persons {
		res.Persons[i].CapitalTaxable, res.Persons[i].AllowanceLeft = alloc[i].taxable, alloc[i].left
	}
	return res
}

// Entfernungspauschale for one working day: 2025 0.30 €/km for km 1–20 and 0.38 from km 21; 2026
// 0.38 from the first km (both rates are in Params).
func commutePerDay(p Params, km decimal.Decimal) decimal.Decimal {
	km = km.Floor() // only full kilometres count (§9 Abs. 2 S. 2)
	twenty := decimal.NewFromInt(20)
	first := decimal.Min(km, twenty)
	rest := decimal.Max(decimal.Zero, km.Sub(twenty))
	return first.Mul(p.EntfernungFirst20.Value).Add(rest.Mul(p.EntfernungFrom21.Value))
}

// entfernungspauschale is the year's Pauschale. §9 Abs. 1 S. 3 Nr. 4 S. 2 EStG: «höchstens jedoch
// 4 500 Euro im Kalenderjahr; ein höherer Betrag als 4 500 Euro ist anzusetzen, soweit der
// Arbeitnehmer einen eigenen oder ihm zur Nutzung überlassenen Kraftwagen benutzt». So the
// public-transport days (TransitOfficeDays) are capped at 4 500 € together and the other office
// days, taken as car days, are not (BMF-Schreiben vom 18.11.2021 zu den Entfernungspauschalen: with
// different means of transport on different days the cap holds for the days without a car). Actual
// pass costs above the year's Pauschale count instead (§9 Abs. 2 S. 2, personBase).
func entfernungspauschale(p Params, pi PersonInput) (total, cut, carOnly decimal.Decimal) {
	perDay := commutePerDay(p, pi.CommuteKm)
	transitDays := min(max(0, pi.TransitOfficeDays), pi.OfficeDays)
	public := perDay.Mul(decimal.NewFromInt(int64(transitDays)))
	car := perDay.Mul(decimal.NewFromInt(int64(pi.OfficeDays - transitDays)))
	limit := p.EntfernungCap.Value
	cut, carOnly = decimal.Zero, decimal.Zero
	if limit.IsPositive() {
		if public.GreaterThan(limit) {
			cut, public = public.Sub(limit), limit
		}
		if over := public.Add(car).Sub(limit); over.IsPositive() {
			carOnly = decimal.Min(over, car)
		}
	}
	return public.Add(car), cut, carOnly
}

func personBase(p Params, pi PersonInput) PersonResult {
	r := PersonResult{UserID: pi.UserID}
	entf, cut, carOnly := entfernungspauschale(p, pi)
	r.Pauschale, r.Cut, r.CarOnly = entf.Round(2), cut.Round(2), carOnly.Round(2)
	if pi.OfficeDays > 0 && pi.CommuteMode != CommutePauschale && pi.TransitCost.GreaterThan(entf) {
		// Actual costs of public transport, where they exceed the year's Pauschale (§9 Abs. 2 S. 2);
		// a person who chose the Pauschale only never claims them.
		entf, r.Transit = pi.TransitCost, true
	}
	r.Entfernung = decimal.Max(decimal.Zero, entf.Sub(pi.EmployerCommute())).Round(2)
	r.HomeofficeDays = min(max(0, pi.HomeofficeDays-pi.ArbeitszimmerDays), int(p.HomeofficeMaxDays.Value.IntPart()))
	r.Homeoffice = p.HomeofficePerDay.Value.Mul(decimal.NewFromInt(int64(r.HomeofficeDays)))
	r.Arbeitszimmer = decimal.Max(decimal.Zero, pi.Arbeitszimmer)
	r.WKActual = r.Entfernung.Add(r.Homeoffice).Add(r.Arbeitszimmer).Add(pi.WorkExpenses)
	onTop := decimal.Zero
	if p.UnionFeesOnTop {
		onTop = pi.UnionFees
	} else {
		r.WKActual = r.WKActual.Add(pi.UnionFees)
	}
	if pi.Gross.IsPositive() {
		lump := p.ArbeitnehmerPauschbetrag.Value
		if r.WKActual.LessThan(lump) {
			r.LumpSum = true
			// The lump sum cannot create a loss (§9a S. 2).
			r.WK = decimal.Min(lump, pi.Gross)
		} else {
			r.WK = r.WKActual
		}
		r.WK = r.WK.Add(onTop)
	}
	r.EinkuenfteN = pi.Gross.Sub(r.WK)

	// Vorsorge (§10 Abs. 1 Nr. 2, 3, 3a): pension contributions incl. the employer share up to the
	// cap, minus the tax-free employer share; basic health (−4 % for Krankengeld) and care insurance
	// in full, other insurance only while the cap is not used up by them.
	r.Altersvorsorge = altersvorsorgePool(p.AltersvorsorgeCap.Value, pi).Deductible
	r.VorsBasis, r.VorsOther, r.VorsCap, r.KVSubsidyEstimate = vorsorgeInputs(p, pi)
	r.SonstigeVors = sonstigeVorsorge(r.VorsBasis, r.VorsOther, r.VorsCap)
	return r
}

// vorsorgeInputs are one person's Basis, other insurance and cap (spec §5.5). The tax-free employer
// subsidy (LStB Nr. 24) reduces only directly paid premiums; LStB Nr. 25/26 are the employee's own
// share already. Voluntary GKV paid directly loses 4 % for the Krankengeld entitlement every
// employee has (§10 Abs. 1 Nr. 3 S. 4); without a KV/PV split the whole amount is reduced, which
// errs on the low side by 4 % of the PV part. The cap is 1,900 € for every employee (an employee is
// entitled to the employer's subsidy or Beihilfe) and for anyone whose KV someone else bears in part,
// 2,800 € only for a non-employee paying KV entirely alone.
//
// est is the subsidy assumed when the LStB shows none although an employee in the statutory
// pension insurance pays PKV or voluntary GKV directly: such an employee always gets the §257 SGB V
// subsidy, and a certificate stored before lines 24a–c were read has them empty. Half the premiums
// are assumed (the employer's share is at most half), so the Basis is never overstated; R039 asks
// for the certificate.
func vorsorgeInputs(p Params, pi PersonInput) (basis, other, cap, est decimal.Decimal) {
	gkvSelf := pi.GKVBasisSelf
	employee := pi.Gross.IsPositive()
	if employee {
		gkvSelf = gkvSelf.Mul(dec("0.96"))
	}
	premiums := pi.PKVBasis.Add(pi.PPVBasis).Add(pi.GKVBasisSelf)
	direct := pi.PKVBasis.Add(pi.PPVBasis).Add(gkvSelf)
	subsidy := pi.KVSubsidy
	if subsidy.IsZero() && premiums.IsPositive() && employee && pi.RVEmployee.IsPositive() {
		est = premiums.Mul(dec("0.5")).Round(2)
		subsidy = est
	}
	toDirect := decimal.Min(subsidy, direct)
	kv, pv := pi.ownKVPV(subsidy.Sub(toDirect))
	basis = decimal.Max(decimal.Zero, kv.Mul(dec("0.96")).Add(pv).Add(direct).
		Sub(toDirect).Sub(pi.KVRefund)).Round(2)
	other = pi.AVEmployee.Add(pi.KVZusatz).Add(pi.OtherInsurance).Round(2)
	cap = p.SonstigeVorsorgeCap.Value
	if direct.IsPositive() && !employee && pi.KVEmployee.IsZero() && pi.KVSubsidy.IsZero() &&
		p.SonstigeVorsorgeCapSelf.Value.IsPositive() {
		cap = p.SonstigeVorsorgeCapSelf.Value
	}
	return basis, other, cap, est
}

// ownKVPV is the person's own KV and PV on the certificates and payslips (LStB Nr. 25, 26) once the
// part of the employer's tax-free subsidies (Nr. 24a–c) that no directly paid premium takes (left) is
// set off. A voluntary GKV member whose employer pays the Kasse (Firmenzahler) has the whole
// contribution, the employer's half included, in Nr. 25/26 and the subsidy (§257 SGB V, §61 SGB XI,
// tax-free under §3 Nr. 62 EStG) in Nr. 24a/24c (BMF-Schreiben zur Ausstellung der elektronischen
// Lohnsteuerbescheinigung, zu Nr. 24 bis 26). Contributions in direct economic connection with
// tax-free income are no Vorsorgeaufwendungen (§10 Abs. 2 S. 1 Nr. 1 EStG), so only the difference
// is the member's own; the 4 % Krankengeld reduction (§10 Abs. 1 Nr. 3 S. 4 EStG) then applies to
// that KV share. A compulsory member's Nr. 25/26 is the employee's share and Nr. 24 is empty, so
// nothing changes for him. The subsidy left is split between KV and PV as Nr. 24c is to the whole.
func (pi PersonInput) ownKVPV(left decimal.Decimal) (kv, pv decimal.Decimal) {
	if !left.IsPositive() || !pi.KVSubsidy.IsPositive() {
		return pi.KVEmployee, pi.PVEmployee
	}
	pvLeft := left.Mul(decimal.Min(decimal.Max(pi.PVSubsidy, decimal.Zero), pi.KVSubsidy)).Div(pi.KVSubsidy).Round(2)
	kvLeft := left.Sub(pvLeft)
	kv = pi.KVEmployee.Sub(decimal.Max(decimal.Zero, decimal.Min(kvLeft, pi.KVEmployee)))
	pv = pi.PVEmployee.Sub(decimal.Max(decimal.Zero, decimal.Min(pvLeft, pi.PVEmployee)))
	return kv, pv
}

// ownKVPVLStB is ownKVPV with the directly paid premiums (unreduced) taking the subsidy first.
func (pi PersonInput) ownKVPVLStB() (kv, pv decimal.Decimal) {
	direct := pi.PKVBasis.Add(pi.PPVBasis).Add(pi.GKVBasisSelf)
	return pi.ownKVPV(decimal.Max(decimal.Zero, pi.KVSubsidy.Sub(direct)))
}

func sonstigeVorsorge(basis, other, cap decimal.Decimal) decimal.Decimal {
	return decimal.Max(basis, decimal.Min(cap, basis.Add(other))).Round(2)
}

// separateVorsorge sums the per-person Höchstbeträge.
func separateVorsorge(base []PersonResult) VorsorgeBreakdown {
	v := VorsorgeBreakdown{Absorbed: len(base) > 0}
	for _, r := range base {
		v.Basis, v.Other, v.Cap = v.Basis.Add(r.VorsBasis), v.Other.Add(r.VorsOther), v.Cap.Add(r.VorsCap)
		v.Deductible = v.Deductible.Add(r.SonstigeVors)
		v.Headroom = v.Headroom.Add(decimal.Max(decimal.Zero, r.VorsCap.Sub(r.VorsBasis)))
		v.Absorbed = v.Absorbed && r.VorsBasis.GreaterThanOrEqual(r.VorsCap)
	}
	return v
}

// jointVorsorge pools the spouses' Basis, caps and other insurance (§10 Abs. 4 S. 3): one common
// Höchstbetrag, so a spouse's unused cap takes the other's insurance.
func jointVorsorge(base []PersonResult) VorsorgeBreakdown {
	var v VorsorgeBreakdown
	for _, r := range base {
		v.Basis, v.Other, v.Cap = v.Basis.Add(r.VorsBasis), v.Other.Add(r.VorsOther), v.Cap.Add(r.VorsCap)
	}
	v.Deductible = sonstigeVorsorge(v.Basis, v.Other, v.Cap)
	v.Absorbed = v.Basis.GreaterThanOrEqual(v.Cap)
	v.Headroom = decimal.Max(decimal.Zero, v.Cap.Sub(v.Basis))
	return v
}

type capAlloc struct{ taxable, left decimal.Decimal }

// allocateAllowance applies the Sparer-Pauschbetrag: 1,000 per person, pooled (2,000) and with
// losses offset between spouses when assessed jointly (§20 Abs. 9 S. 2, 3).
func allocateAllowance(p Params, in Input, joint bool) []capAlloc {
	out := make([]capAlloc, len(in.Persons))
	allowance := p.SparerPauschbetrag.Value
	if !joint {
		for i, pi := range in.Persons {
			pos := decimal.Max(decimal.Zero, pi.CapitalIncome)
			out[i] = capAlloc{taxable: decimal.Max(decimal.Zero, pos.Sub(allowance)), left: decimal.Max(decimal.Zero, allowance.Sub(pos))}
		}
		return out
	}
	// Joint: offset a spouse's net loss against the other's income, then share the pooled allowance.
	incomes := make([]decimal.Decimal, len(in.Persons))
	for i, pi := range in.Persons {
		incomes[i] = pi.CapitalIncome
	}
	for i := range incomes {
		for j := range incomes {
			if i != j && incomes[i].IsNegative() && incomes[j].IsPositive() {
				use := decimal.Min(incomes[j], incomes[i].Neg())
				incomes[j], incomes[i] = incomes[j].Sub(use), incomes[i].Add(use)
			}
		}
	}
	pool := allowance.Mul(decimal.NewFromInt(int64(len(in.Persons))))
	for i := range incomes {
		own := decimal.Min(decimal.Max(decimal.Zero, incomes[i]), allowance)
		incomes[i], pool = incomes[i].Sub(own), pool.Sub(own)
	}
	for i := range incomes {
		extra := decimal.Min(decimal.Max(decimal.Zero, incomes[i]), pool)
		incomes[i], pool = incomes[i].Sub(extra), pool.Sub(extra)
		out[i].taxable = decimal.Max(decimal.Zero, incomes[i])
	}
	for i := range out {
		out[i].left = pool.Div(decimal.NewFromInt(int64(len(out)))).Round(2)
	}
	return out
}

// capitalTax is the Abgeltungsteuer on a taxable amount for one person, §32d Abs. 1 S. 4:
// (e − 4q) / (4 + k) with foreign tax q and church rate k — 25 % reduced for church members so
// that church tax is deductible, the foreign tax credited inside that reduction — then Soli 5.5 %
// and KiSt k on it.
func capitalTax(p Params, pi PersonInput, taxable decimal.Decimal) decimal.Decimal {
	if !taxable.IsPositive() {
		return decimal.Zero
	}
	k := decimal.Zero
	if pi.Church {
		k = ChurchRate(pi.State)
	}
	rate := p.AbgeltungRate.Value
	// (e − 4q)/(4 + k) = (e·rate − q)/(1 + k·rate) for rate = 1/4.
	kapest := decimal.Max(decimal.Zero,
		taxable.Mul(rate).Sub(pi.CapitalForeignTax).Div(decimal.NewFromInt(1).Add(k.Mul(rate))))
	return kapest.Add(kapest.Mul(soliRate)).Add(kapest.Mul(k)).Round(2)
}

func withheld(pi PersonInput) decimal.Decimal {
	return pi.LohnsteuerPaid.Add(pi.SoliPaid).Add(pi.KiStPaid).
		Add(pi.CapitalKapESt).Add(pi.CapitalSoli).Add(pi.CapitalKiSt)
}

// sonderausgaben of one person: wage church tax paid plus donations (capped at 20 % of the
// Gesamtbetrag der Einkünfte), at least the Pauschbetrag.
func sonderausgaben(p Params, kist, donations, gde decimal.Decimal, persons int64) decimal.Decimal {
	cap := decimal.Max(decimal.Zero, gde.Mul(dec("0.2")))
	sa := kist.Add(decimal.Min(donations, cap))
	return decimal.Max(sa, p.SonderausgabenPausch.Value.Mul(decimal.NewFromInt(persons)))
}

func credit35a(p Params, haushaltsnah, handwerker, minijob, share decimal.Decimal) decimal.Decimal {
	r := p.Rate35a.Value
	c := decimal.Min(haushaltsnah.Mul(r), p.Cap35aHaushaltsnah.Value.Mul(share)).
		Add(decimal.Min(handwerker.Mul(r), p.Cap35aHandwerker.Value.Mul(share))).
		Add(decimal.Min(minijob.Mul(r), p.Cap35aMinijob.Value.Mul(share)))
	return c.Round(2)
}

var half = dec("0.5")

func separate(p Params, in Input, base []PersonResult) Variant {
	v := Variant{Kind: AssessSeparate, Vorsorge: separateVorsorge(base)}
	alloc := allocateAllowance(p, in, false)
	// Household items without a person count half for each spouse (§26a Abs. 2 S. 2); units.go says
	// what persons assessed alone count.
	share := separateShare(in)
	for i, pi := range in.Persons {
		v.Altersvorsorge = v.Altersvorsorge.add(altersvorsorgePool(p.AltersvorsorgeCap.Value, pi))
		gde := base[i].EinkuenfteN
		capTax := capitalAssessed(pi, capitalTax(p, pi, alloc[i].taxable))
		if in.CapitalInTariff {
			gde = gde.Add(alloc[i].taxable)
			capTax = decimal.Zero
		}
		sa := sonderausgaben(p, pi.KiStPaid, pi.Donations.Add(in.Donations.Mul(share)), gde, 1)
		agb := agbSeparate(p.Year, in, i, gde, share)
		v.AGB = v.AGB.addSeparate(agb)
		zve := decimal.Max(decimal.Zero, gde.Sub(base[i].Altersvorsorge).Sub(base[i].SonstigeVors).Sub(sa).Sub(agb.Total).
			Sub(pi.Unterhalt).Sub(in.Unterhalt.Mul(share))).Floor()
		est := p.Tariff.Tax(zve)
		credit := decimal.Min(est, credit35a(p, in.Haushaltsnah.Mul(share), in.Handwerker.Mul(share), in.Minijob.Mul(share), share))
		est = est.Sub(credit)
		soli := Soli(est, p.SoliFreigrenze.Value)
		kist := decimal.Zero
		if pi.Church {
			kist = est.Mul(ChurchRate(pi.State)).Round(2)
		}
		mr := p.Tariff.MarginalRate(zve, false)
		pt := PersonTax{UserID: pi.UserID, ZvE: zve, ESt: est, Soli: soli, KiSt: kist, MarginalRate: mr}
		pt.capitalPart(pi, capTax)
		v.PerPerson = append(v.PerPerson, pt)
		v.ZvE, v.ESt, v.Credit35a = v.ZvE.Add(zve), v.ESt.Add(est), v.Credit35a.Add(credit)
		v.Soli, v.KiSt, v.CapitalTax = v.Soli.Add(soli), v.KiSt.Add(kist), v.CapitalTax.Add(capTax)
		v.Withheld = v.Withheld.Add(withheld(pi))
		v.MarginalRate = decimal.Max(v.MarginalRate, mr)
	}
	return finish(v)
}

func joint(p Params, in Input, base []PersonResult) Variant {
	v := Variant{Kind: AssessJoint, Vorsorge: jointVorsorge(base)}
	alloc := allocateAllowance(p, in, true)
	// One Höchstbetrag for the couple (§10 Abs. 3 S. 2 EStG): 2 × cap minus both spouses' GRV.
	v.Altersvorsorge = altersvorsorgePool(p.AltersvorsorgeCap.Value.Mul(decimal.NewFromInt(int64(len(in.Persons)))), in.Persons...)
	vors := v.Vorsorge.Deductible.Add(v.Altersvorsorge.Deductible)
	var gde, kistPaid, donations, capTax decimal.Decimal
	personCap := make([]decimal.Decimal, len(in.Persons))
	unterhalt := in.Unterhalt
	for i, pi := range in.Persons {
		unterhalt = unterhalt.Add(pi.Unterhalt)
		gde = gde.Add(base[i].EinkuenfteN)
		kistPaid = kistPaid.Add(pi.KiStPaid)
		donations = donations.Add(pi.Donations)
		if in.CapitalInTariff {
			gde = gde.Add(alloc[i].taxable)
		} else {
			personCap[i] = capitalAssessed(pi, capitalTax(p, pi, alloc[i].taxable))
			capTax = capTax.Add(personCap[i])
		}
		v.Withheld = v.Withheld.Add(withheld(pi))
	}
	sa := sonderausgaben(p, kistPaid, donations.Add(in.Donations), gde, 2)
	v.AGB = agbJoint(p.Year, in, gde)
	zve := decimal.Max(decimal.Zero, gde.Sub(vors).Sub(sa).Sub(v.AGB.Total).Sub(unterhalt)).Floor()
	est := p.Tariff.Splitting(zve)
	credit := decimal.Min(est, credit35a(p, in.Haushaltsnah, in.Handwerker, in.Minijob, decimal.NewFromInt(1)))
	est = est.Sub(credit)
	v.ZvE, v.ESt, v.Credit35a, v.CapitalTax = zve, est, credit, capTax
	v.Soli = Soli(est, p.SoliFreigrenze.Value.Mul(two))
	v.MarginalRate = p.Tariff.MarginalRate(zve, true)

	// Church tax of a couple: each member pays on their share of the joint tax, split in the ratio
	// of the taxes they would pay under the Grundtarif (§51a Abs. 2 EStG with the Länder laws).
	weights := make([]decimal.Decimal, len(in.Persons))
	var sum decimal.Decimal
	for i := range in.Persons {
		single := decimal.Max(decimal.Zero, base[i].EinkuenfteN.Sub(base[i].Altersvorsorge).Sub(base[i].SonstigeVors)).Floor()
		if in.CapitalInTariff {
			single = single.Add(alloc[i].taxable)
		}
		weights[i] = p.Tariff.Tax(single)
		sum = sum.Add(weights[i])
	}
	for i, pi := range in.Persons {
		w := half
		if sum.IsPositive() {
			w = weights[i].Div(sum)
		}
		kist := decimal.Zero
		if pi.Church {
			kist = est.Mul(w).Mul(ChurchRate(pi.State)).Round(2)
		}
		v.KiSt = v.KiSt.Add(kist)
		pt := PersonTax{UserID: pi.UserID, ESt: est.Mul(w).Round(2), KiSt: kist, MarginalRate: v.MarginalRate}
		pt.capitalPart(pi, personCap[i])
		v.PerPerson = append(v.PerPerson, pt)
	}
	return finish(v)
}

func finish(v Variant) Variant {
	v.Total = v.ESt.Add(v.Soli).Add(v.KiSt).Add(v.CapitalTax).Round(2)
	v.Withheld = v.Withheld.Round(2)
	v.Refund = v.Withheld.Sub(v.Total)
	return v
}
