package tax

import (
	"slices"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Basisversorgung room (§10 Abs. 1 Nr. 2, Abs. 3 EStG): R030 per person (single or separate
// assessment) and R130 for a jointly assessed couple, whose Höchstbetrag is doubled and shared
// (§10 Abs. 3 S. 2). Both measure the room against the year's statutory pension contributions
// (GRV, employee + employer share) as they will stand on 31.12.: in the running year the months
// still to come are projected from the payslips (grvYear).

// GRVYear is one person's statutory pension contributions of a year, employee and employer share.
type GRVYear struct {
	PaidEmployee decimal.Decimal // the sources' line 23a / payslip RV
	PaidEmployer decimal.Decimal // line 22a, or the equal share of payslip months
	// Employee and Employer are the year's figures: paid plus the estimated rest (equal shares).
	Employee decimal.Decimal
	Employer decimal.Decimal
	// Regular is the employee's ordinary monthly contribution the estimate uses (the lower median
	// of the payslip months, so an RSU or bonus month does not count as ordinary); Projected the
	// months after the last one on file; Missing the months inside an employment, up to the last
	// month on file, that hold no GRV figure (a payslip read without its SV block, one waiting for
	// review, or no payslip at all: R131/R132 ask to fix them), estimated like the months to come;
	// Capped that the annual BBG RV limits the estimate.
	Regular   decimal.Decimal
	Projected int
	Missing   []int
	Capped    bool
}

// Total is the year's GRV, employee + employer share.
func (g GRVYear) Total() decimal.Decimal { return g.Employee.Add(g.Employer) }

// Estimated reports whether any month of the figure is an estimate.
func (g GRVYear) Estimated() bool { return g.Projected > 0 || len(g.Missing) > 0 }

// grvYear is person i's GRV for the year. Only a year still running (Today inside it) is
// estimated; a past year counts what the certificates and payslips say. The contribution is due on
// the wage up to the annual BBG RV (§157, §159 SGB VI; a one-off payment against the pro-rata
// annual BBG, §23a SGB IV): once the year's employee share reaches BBG × rate / 2, later months add
// nothing, and an ordinary month never exceeds a twelfth of it.
//
// A month of the employment without a GRV figure is not a month without GRV: the contribution is
// due on every month's wage (§157, §162 Nr. 1 SGB VI), so counting it as zero understates the year
// by about a twelfth and overstates the Basisrente room (R030/R130) by as much. Such a month is
// estimated with the ordinary month, under the same BBG cap.
func (c *RuleContext) grvYear(i int) GRVYear {
	pi := c.Input.Persons[i]
	g := GRVYear{PaidEmployee: pi.RVEmployee, PaidEmployer: pi.RVEmployer, Employee: pi.RVEmployee, Employer: pi.RVEmployer}
	bp, ok := BescheidParamsFor(c.Year.Year)
	if !ok || c.Today.Year() != c.Year.Year || !pi.RVEmployee.IsPositive() {
		return g
	}
	last, covered := 0, 0
	var monthly []decimal.Decimal
	var byMonth [13]decimal.Decimal
	var figured [13]bool // a certificate span or a payslip month with GRV says the month
	var spans [][2]int   // per employment: its first and last month on file
	for _, w := range c.Facts.Wages {
		if w.UserID != pi.UserID {
			continue
		}
		if w.Certificate && len(w.CertificateSpans) == 0 && len(w.PayslipMonths) == 0 {
			return g // a certificate without its months: a whole year on file
		}
		first, end := 13, 0
		for _, s := range w.CertificateSpans {
			last, covered = max(last, s.To), covered+s.To-s.From+1
			first, end = min(first, s.From), max(end, s.To)
			for m := max(s.From, 1); m <= min(s.To, 12); m++ {
				figured[m] = true
			}
		}
		for _, m := range w.PayslipMonths {
			last, covered = max(last, m), covered+1
			first, end = min(first, m), max(end, m)
		}
		for _, m := range w.SlipMonths { // a payslip waiting for review still shows the job ran
			first, end = min(first, m.Month), max(end, m.Month)
			if !m.Review && !m.Gross.IsPositive() && m.Month >= 1 && m.Month <= 12 {
				figured[m.Month] = true // no wage that month (Elternzeit, Krankengeld): no GRV due
			}
		}
		paysRV := w.RVEmployee.IsPositive()
		for m := 1; m <= 12; m++ {
			byMonth[m] = byMonth[m].Add(w.RVByMonth[m])
			if w.RVByMonth[m].IsPositive() {
				figured[m], paysRV = true, true
			}
		}
		// Only an employment that pays GRV at all has months to fill: a Minijob exempt from RV
		// (§6 Abs. 1b SGB VI) or a member of a Versorgungswerk prints none in any month.
		if first <= end && paysRV {
			spans = append(spans, [2]int{max(first, 1), min(end, 12)})
		}
	}
	for m := 1; m <= 12; m++ {
		if byMonth[m].IsPositive() {
			monthly = append(monthly, byMonth[m])
		}
	}
	for m := 1; m <= min(last, 12); m++ {
		// Only inside an employment: before the first month and between two jobs there may have
		// been no job at all.
		if !figured[m] && slices.ContainsFunc(spans, func(s [2]int) bool { return s[0] <= m && m <= s[1] }) {
			g.Missing = append(g.Missing, m)
		}
	}
	if last == 0 || last >= 12 && len(g.Missing) == 0 {
		return g
	}
	half := bp.RVRate.Value.Div(two)
	annualCap := bp.BBGRV.Value.Mul(half).Round(2)
	switch {
	case len(monthly) > 0:
		slices.SortFunc(monthly, decimal.Decimal.Cmp)
		g.Regular = monthly[(len(monthly)-1)/2]
	case covered > 0:
		g.Regular = pi.RVEmployee.Div(decimal.NewFromInt(int64(covered))).Round(2)
	}
	g.Regular = decimal.Min(g.Regular, annualCap.Div(decimal.NewFromInt(12)).Round(2))
	g.Projected = max(0, 12-last)
	add := g.Regular.Mul(decimal.NewFromInt(int64(g.Projected + len(g.Missing))))
	if left := decimal.Max(decimal.Zero, annualCap.Sub(pi.RVEmployee)); add.GreaterThanOrEqual(left) {
		add, g.Capped = left, true
	}
	g.Employee, g.Employer = pi.RVEmployee.Add(add), pi.RVEmployer.Add(add)
	return g
}

// yearEndInput is the calculation input with every person's GRV as projected for 31.12. and the
// Basisrente a standing order still pays by then (ruerupScheduled).
func (c *RuleContext) yearEndInput() (Input, []GRVYear) {
	in := c.Input.Clone()
	grv := make([]GRVYear, len(in.Persons))
	for i := range in.Persons {
		grv[i] = c.grvYear(i)
		in.Persons[i].RVEmployee, in.Persons[i].RVEmployer = grv[i].Employee, grv[i].Employer
		in.Persons[i].Ruerup = in.Persons[i].Ruerup.Add(c.ruerupScheduled(in.Persons[i].UserID))
	}
	return in, grv
}

// ruerupScheduled is the Basisrente a person's standing orders still pay in the running year: the
// register's expected year amount (paid + the rest of the pattern, scheduledRest) minus the bookings
// counted so far. Without it the room would invite a top-up the December charges already fill.
func (c *RuleContext) ruerupScheduled(user uuid.UUID) decimal.Decimal {
	if c.Today.Year() != c.Year.Year {
		return decimal.Zero
	}
	sum := decimal.Zero
	for _, v := range c.Facts.Insurances {
		y := v.Year
		if v.Type != InsRuerup || v.Status == InsuranceDismissed || y == nil || y.AmountSource != "bookings" ||
			y.EstimatedEUR == nil {
			continue
		}
		holder := v.OwnerID
		if v.PolicyholderUserID != nil {
			holder = *v.PolicyholderUserID
		}
		// The rest follows the counted bookings: only while the policy's item is confirmed (a
		// suggested or rejected one counts nothing yet, R036).
		counted := slices.ContainsFunc(c.Items, func(it Item) bool {
			return it.Status == ItemConfirmed && it.Category == CatRuerup && it.InsuranceID != nil && *it.InsuranceID == v.ID
		})
		if holder == user && counted {
			sum = sum.Add(decimal.Max(decimal.Zero, y.EstimatedEUR.Sub(y.AmountEUR)))
		}
	}
	return sum
}

// savingOn is how much less tax the household pays with mod applied to base (whole euros).
func (c *RuleContext) savingOn(base Input, mod func(*Input)) decimal.Decimal {
	in := base.Clone()
	mod(&in)
	return c.total(base).Sub(c.total(in)).Round(0)
}

// roomUsable: a Basisrente payment counts in the year it is paid (§11 Abs. 2 EStG), so the room of
// a year already over can no longer be filled; R030/R130 only speak of a year not yet ended.
func (c *RuleContext) roomUsable() bool { return c.Today.IsZero() || c.Today.Year() <= c.Year.Year }

func (c *RuleContext) assessedJointly() bool {
	return c.couple() && c.Result.Joint != nil && c.Result.Chosen(c.Choice()).Kind == AssessJoint
}

var thousand = decimal.NewFromInt(1000)

// RuerupRoom is the Basisrente room of the year as estimate_tax and the findings show it: one
// figure for a jointly assessed couple, per person otherwise.
type RuerupRoom struct {
	Joint bool
	Cap   decimal.Decimal
	GRV   decimal.Decimal // year-end GRV, employee + employer share, of the persons in the pool
	// Ruerup is the Basisrente counted plus Scheduled, what standing orders still pay by 31.12.
	Ruerup    decimal.Decimal
	Scheduled decimal.Decimal
	Room      decimal.Decimal
	// Persons: per person the own GRV and room (cap − own GRV − own Rürup) and, jointly, the
	// suggested part of the shared room (in proportion to the own rooms).
	Persons []PersonRoom
}

// PersonRoom is one person's part of the Basisrente room.
type PersonRoom struct {
	UserID    uuid.UUID
	GRV       GRVYear
	Ruerup    decimal.Decimal // counted + Scheduled
	Scheduled decimal.Decimal
	Own       decimal.Decimal
	Split     decimal.Decimal
}

// RuerupRoom computes the room on the year-end input.
func (c *RuleContext) RuerupRoom() RuerupRoom {
	in, grv := c.yearEndInput()
	cap := c.Params.AltersvorsorgeCap.Value
	r := RuerupRoom{Joint: c.assessedJointly(), Cap: cap}
	for i, pi := range in.Persons {
		own := altersvorsorgePool(cap, pi).Room
		sched := pi.Ruerup.Sub(c.Input.Persons[i].Ruerup)
		r.Persons = append(r.Persons, PersonRoom{UserID: pi.UserID, GRV: grv[i], Ruerup: pi.Ruerup, Scheduled: sched,
			Own: own, Split: own})
		r.GRV, r.Ruerup, r.Scheduled = r.GRV.Add(grv[i].Total()), r.Ruerup.Add(pi.Ruerup), r.Scheduled.Add(sched)
	}
	if !r.Joint {
		r.Cap = cap.Mul(decimal.NewFromInt(int64(len(in.Persons))))
		for _, p := range r.Persons {
			r.Room = r.Room.Add(p.Own)
		}
		return r
	}
	pool := altersvorsorgePool(cap.Mul(two), in.Persons...)
	r.Cap, r.Room = pool.Cap, pool.Room
	var owns decimal.Decimal
	for _, p := range r.Persons {
		owns = owns.Add(p.Own)
	}
	left := r.Room
	for k := range r.Persons {
		switch {
		case !owns.IsPositive():
			r.Persons[k].Split = decimal.Zero
		case k == len(r.Persons)-1:
			r.Persons[k].Split = left // the rest, so the parts add up to the room
		default:
			r.Persons[k].Split = r.Room.Mul(r.Persons[k].Own).Div(owns).Round(0)
			left = left.Sub(r.Persons[k].Split)
		}
	}
	return r
}

func (c *RuleContext) roomCites(projected bool) []Citation {
	cites := []Citation{paramCite("Höchstbetrag Altersvorsorge", c.Params.AltersvorsorgeCap), lawCite(srcEStG10Abs3)}
	if bp, ok := BescheidParamsFor(c.Year.Year); ok && projected {
		cites = append(cites, paramCite("BBG RV", bp.BBGRV), paramCite("Beitragssatz RV", bp.RVRate))
	}
	return cites
}

// --- R030: Basisrente room of a person (single or separate assessment) ---

func ruleRuerup(c *RuleContext) []Draft {
	if c.assessedJointly() || !c.roomUsable() {
		return nil // R130: one room for the couple; a past year's room cannot be paid any more
	}
	in, _ := c.yearEndInput()
	room := c.RuerupRoom()
	var out []Draft
	for i, pi := range in.Persons {
		pr := room.Persons[i]
		if !pi.Gross.IsPositive() || !pr.Own.IsPositive() {
			continue
		}
		per1000 := c.savingOn(in, func(in *Input) { in.Persons[i].Ruerup = in.Persons[i].Ruerup.Add(thousand) })
		full := c.savingOn(in, func(in *Input) { in.Persons[i].Ruerup = in.Persons[i].Ruerup.Add(pr.Own) })
		out = append(out, Draft{Key: pi.UserID.String(), Severity: SevInfo, Form: FormVorsorge, Person: uid(pi.UserID),
			Effect: positive(per1000), Private: !c.shared,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "room_eur": money(pr.Own),
				"cap_eur": money(room.Cap.Div(decimal.NewFromInt(int64(len(in.Persons))))), "grv_eur": money(pr.GRV.Total()),
				"full_effect_eur": money(full)},
			Cites: c.roomCites(pr.GRV.Estimated())})
	}
	return out
}

// --- R130: Basisrente room of a jointly assessed couple ---

// ruleJointRuerup shows the couple's one Höchstbetrag (2 × cap) minus both spouses' GRV and
// Rürup, with a suggested split in proportion to each spouse's own room: a spouse without own GRV
// brings the whole share. Who pays does not change the joint deduction; the contract must be the
// payer's own (§10 Abs. 1 Nr. 2 Buchst. b EStG).
func ruleJointRuerup(c *RuleContext) []Draft {
	if !c.assessedJointly() || !c.roomUsable() {
		return nil
	}
	in, _ := c.yearEndInput()
	ti, si, ok := in.spouses()
	pa, pb, okP := c.spousePersons()
	if !ok || !okP || !in.Persons[ti].Gross.IsPositive() && !in.Persons[si].Gross.IsPositive() {
		return nil
	}
	room := c.RuerupRoom()
	if !room.Room.IsPositive() {
		return nil
	}
	per1000 := c.savingOn(in, func(in *Input) { in.Persons[ti].Ruerup = in.Persons[ti].Ruerup.Add(thousand) })
	full := c.savingOn(in, func(in *Input) { in.Persons[ti].Ruerup = in.Persons[ti].Ruerup.Add(room.Room) })
	a, b := room.Persons[ti], room.Persons[si]
	projected := a.GRV.Estimated() || b.GRV.Estimated()
	return []Draft{{Key: "joint", Severity: SevInfo, Form: FormVorsorge, Effect: positive(per1000), Private: !c.shared,
		Params: map[string]string{"room_eur": money(room.Room), "cap_eur": money(room.Cap), "grv_eur": money(room.GRV),
			"ruerup_eur": money(room.Ruerup), "full_effect_eur": money(full),
			"person_a": pa.DisplayName, "split_a_eur": money(a.Split), "grv_a_eur": money(a.GRV.Total()),
			"person_b": pb.DisplayName, "split_b_eur": money(b.Split), "grv_b_eur": money(b.GRV.Total())},
		Cites: c.roomCites(projected)}}
}

func vorsorgeRules() []Rule {
	return []Rule{{"R130", ruleJointRuerup}}
}
