package tax

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Snapshot is everything known about a household year in one viewer's scope: the year row, the
// persons, the items and what the sources returned. The calculation, the rules and the filling
// sheet are pure functions of it.
type Snapshot struct {
	// Viewer is the caller (uuid.Nil in pure tests): the register hides a spouse's bank-only
	// purchase the viewer's own purchase covers (§6.4).
	Viewer  uuid.UUID
	Params  Params
	Year    Year
	Persons []Person
	Items   []Item
	Facts   Facts
	Today   time.Time
	// Notices are the Einkommensteuer notices of the year the viewer sees (§9.37, rules_bescheid.go).
	Notices []TaxNotice
	// DeadlineRules are the deadline law of the household's region (region.go; nil = the
	// installation default).
	DeadlineRules region.DeadlineRules
	// Unit is the year's tax unit derived from the household's persons and relationships (units.go);
	// nil derives it from Persons alone (pure tests).
	Unit *Unit
}

// Shared reports whether every fact and item the calculation uses is visible to the household.
// Findings derived from the calculation are private to the viewer otherwise, so a household
// finding never reveals a spouse's private payslip or broker data (ARCHITECTURE.md §1 privacy).
func (s Snapshot) Shared() bool {
	for _, w := range s.Facts.Wages {
		if w.Visibility != scope.Household {
			return false
		}
	}
	for _, w := range s.Facts.Workdays {
		if w.Visibility != scope.Household {
			return false
		}
	}
	for _, b := range s.Facts.Capital {
		if b.Visibility != scope.Household {
			return false
		}
	}
	dups := s.duplicateItems()
	superseded := s.medicalSuperseded()
	for _, it := range s.Items {
		if _, dup := dups[it.ID]; dup || superseded[it.ID] {
			continue
		}
		if it.Status == ItemConfirmed && it.Visibility != scope.Household {
			return false
		}
	}
	if s.Facts.AZ != nil && s.Facts.AZ.Applies() { // the viewer's private Arbeitszimmer (§9.74)
		return false
	}
	return len(s.medicalUnshared()) == 0 // the private sums standing in for superseded items
}

// Person returns the person of a user.
func (s Snapshot) Person(id uuid.UUID) (Person, bool) {
	for _, p := range s.Persons {
		if p.UserID == id {
			return p, true
		}
	}
	return Person{}, false
}

// Input turns the snapshot into the calculation input: wages, workdays and capital per person
// from the sources, confirmed items by category. Suggested items do not count until a person
// confirms them.
func (s Snapshot) Input() Input {
	in := Input{Persons: make([]PersonInput, len(s.Persons)), Unit: s.TaxUnit()}
	index := map[uuid.UUID]int{}
	for i, p := range s.Persons {
		index[p.UserID] = i
		in.Persons[i] = PersonInput{UserID: p.UserID, Church: p.Church != ChurchNone && p.Church != "",
			State: p.State, CommuteKm: p.CommuteKm, CommuteMode: p.CommuteMode}
	}
	for _, w := range s.Facts.Wages {
		i, ok := index[w.UserID]
		if !ok {
			continue
		}
		pi := &in.Persons[i]
		pi.Gross = pi.Gross.Add(w.Gross)
		pi.LohnsteuerPaid = pi.LohnsteuerPaid.Add(w.Lohnsteuer)
		pi.SoliPaid = pi.SoliPaid.Add(w.Soli)
		pi.KiStPaid = pi.KiStPaid.Add(w.KiSt)
		pi.RVEmployee = pi.RVEmployee.Add(w.RVEmployee)
		// Line 22a for certificate months, the equal employer share for payslip months: without it
		// the Höchstbetrag check and R030 count only half the GRV of a year still on payslips.
		pi.RVEmployer = pi.RVEmployer.Add(w.RVEmployer).Add(w.RVEmployerEstimate)
		pi.KVEmployee = pi.KVEmployee.Add(w.KVEmployee)
		pi.PVEmployee = pi.PVEmployee.Add(w.PVEmployee)
		pi.AVEmployee = pi.AVEmployee.Add(w.AVEmployee)
		pi.TaxFreeCommute = pi.TaxFreeCommute.Add(w.TaxFreeCommute)
		pi.FlatTaxedCommute = pi.FlatTaxedCommute.Add(w.FlatTaxedCommute)
		pi.KVSubsidy = pi.KVSubsidy.Add(w.KVSubsidy)
		pi.PVSubsidy = pi.PVSubsidy.Add(w.PVSubsidy)
	}
	for _, w := range s.Facts.Workdays {
		i, ok := index[w.UserID]
		if !ok {
			continue
		}
		pi := &in.Persons[i]
		pi.OfficeDays += w.OfficeDays
		pi.HomeofficeDays += w.HomeofficeDays
		if !pi.CommuteKm.IsPositive() && w.CommuteKm.IsPositive() {
			pi.CommuteKm = w.CommuteKm
		}
	}
	if f := s.Facts.Commute; f != nil {
		if i, ok := index[f.UserID]; ok { // the viewer's own passes (§9 Abs. 2 S. 2 EStG, commute.go)
			tc := s.transit(f.UserID)
			in.Persons[i].TransitCost = tc.Total
			in.Persons[i].TransitOfficeDays = s.transitOfficeDays(f.UserID, tc, in.Persons[i].OfficeDays)
		}
	}
	if az := s.Facts.AZ; az != nil && az.Applies() {
		if i, ok := index[az.UserID]; ok { // the Arbeitszimmer replaces the Tagespauschale of its months
			in.Persons[i].Arbeitszimmer, in.Persons[i].ArbeitszimmerDays = az.Chosen.Arbeitszimmer, az.InMonthsDays
		}
	}
	for _, b := range s.Facts.Capital {
		i, ok := index[b.UserID]
		if !ok {
			continue
		}
		pi := &in.Persons[i]
		pi.CapitalIncome = pi.CapitalIncome.Add(b.Income).Add(b.FundTaxable)
		pi.CapitalForeignTax = pi.CapitalForeignTax.Add(b.ForeignTax)
		pi.CapitalKapESt = pi.CapitalKapESt.Add(b.KapESt).Add(b.WithheldCombined) // combined: not split yet
		pi.CapitalSoli = pi.CapitalSoli.Add(b.Soli)
		pi.CapitalKiSt = pi.CapitalKiSt.Add(b.KiSt)
	}
	dups := s.duplicateItems()
	superseded := s.medicalSuperseded() // the owner's private Krankheitskosten behind a shared total
	for _, it := range s.Items {
		if it.Status != ItemConfirmed {
			continue
		}
		if _, dup := dups[it.ID]; dup || superseded[it.ID] {
			continue
		}
		addItem(&in, index, it.Category, it.PersonUserID, it.Deductible())
	}
	for p, v := range s.medicalUnshared() {
		addItem(&in, index, CatKrankheit, &p, v)
	}
	return in
}

// addItem adds a deductible amount of a category to the input. Per-person categories without a
// known person are ignored (the API refuses to create them).
func addItem(in *Input, index map[uuid.UUID]int, c Category, person *uuid.UUID, amount decimal.Decimal) {
	if addMedicalItem(in, index, c, person, amount) {
		return
	}
	var pi *PersonInput
	if person != nil {
		if i, ok := index[*person]; ok {
			pi = &in.Persons[i]
		}
	}
	switch c {
	case CatHaushaltsnah:
		in.Haushaltsnah = in.Haushaltsnah.Add(amount)
	case CatHandwerker:
		in.Handwerker = in.Handwerker.Add(amount)
	case CatMinijob:
		in.Minijob = in.Minijob.Add(amount)
	case CatSpende:
		if pi != nil {
			pi.Donations = pi.Donations.Add(amount)
		} else {
			in.Donations = in.Donations.Add(amount)
		}
	case CatUnterhalt:
		if pi != nil {
			pi.Unterhalt = pi.Unterhalt.Add(amount)
		} else {
			in.Unterhalt = in.Unterhalt.Add(amount)
		}
	}
	if pi == nil {
		return
	}
	switch c {
	case CatArbeitsmittel, CatFortbildung, CatWKOther:
		pi.WorkExpenses = pi.WorkExpenses.Add(amount)
	case CatGewerkschaft:
		pi.UnionFees = pi.UnionFees.Add(amount)
	case CatRuerup:
		pi.Ruerup = pi.Ruerup.Add(amount)
	case CatVersicherung, CatBU, CatRenteAlt:
		pi.OtherInsurance = pi.OtherInsurance.Add(amount)
	case CatKapitalLVAlt:
		pi.OtherInsurance = pi.OtherInsurance.Add(amount.Mul(lvAltShare).Round(2))
	case CatKVZusatz, CatPflegeZusatz:
		pi.KVZusatz = pi.KVZusatz.Add(amount)
	case CatPKVBasis:
		pi.PKVBasis = pi.PKVBasis.Add(amount)
	case CatPPVBasis:
		pi.PPVBasis = pi.PPVBasis.Add(amount)
	case CatGKVBasisSelf:
		pi.GKVBasisSelf = pi.GKVBasisSelf.Add(amount)
	case CatKVRefund:
		pi.KVRefund = pi.KVRefund.Add(amount)
	}
}

// Choice is the assessment the household files ("auto" picks the cheaper one).
func (s Snapshot) Choice() Assessment { return s.Year.Assessment.assessment() }

// assessment is the variant a choice files ("" = the cheaper one).
func (c AssessmentChoice) assessment() Assessment {
	switch c {
	case ChoiceJoint:
		return AssessJoint
	case ChoiceSeparate:
		return AssessSeparate
	}
	return ""
}
