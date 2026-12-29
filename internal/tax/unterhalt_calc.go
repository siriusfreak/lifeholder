package tax

import (
	"slices"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// The §33a Abs. 1 calculation (pure; worked examples of the BMF letters of 15.10.2025 in
// unterhalt_calc_test.go). Per household of supported persons (one or a couple living together):
//
//  1. Payments: only transfers to an account count from VZ 2025 (§33a Abs. 1 S. 12; cash and
//     e-wallets are left out). Basic KV/PV the owner paid for a person is assigned to that person
//     first, the rest of the household's transfers per head over everyone living there, entitled or
//     not (BMF Ausland Rn. 20–21).
//  2. Months: a transfer covers the time until the next one and the last one the rest of the year;
//     nothing reaches back before the first transfer (Rn. 24–28). A person below the
//     Regelaltersgrenze without a reason not to work counts only from the month the limit is reached
//     (Erwerbsobliegenheit, Rn. 10–12).
//  3. Höchstbetrag per person: Grundfreibetrag × Ländergruppe × months / 12, rounded up to whole
//     euros (§33a Abs. 3 S. 1), plus the basic KV/PV paid (not cut by the Ländergruppe, Rn. 36).
//  4. Own income: Einkünfte und Bezüge of the months supported (§33a Abs. 3 S. 2), less 624 € ×
//     Ländergruppe × months / 12 each, pooled only within a couple (same relation, example 12).
//  5. Several supporters taxable in Germany share the cap by their payments (§33a Abs. 1 S. 7).
//  6. Deductible = min(payments to the entitled persons, cap); then the Opfergrenze on the owner's
//     verfügbares Nettoeinkommen caps the sum over all households (BMF Allgemein Rn. 22–23).

// UnterhaltInput is everything the calculation reads.
type UnterhaltInput struct {
	Year       int
	Params     UnterhaltParams
	ANP        decimal.Decimal // Arbeitnehmer-Pauschbetrag of the year (wages abroad, Rn. 30)
	Recipients []UnterhaltRecipient
	Years      map[uuid.UUID]UnterhaltYear
	Payments   []UnterhaltPayment
	// NetIncome is the owner's verfügbares Nettoeinkommen; nil = unknown (no Opfergrenze applied,
	// the result says so).
	NetIncome *decimal.Decimal
	Married   bool
	Children  int
	// Assume treats unanswered facts as fulfilled: the potential amount for a hint, never the
	// amount moved into the return.
	Assume bool
}

// Recipient states in a result.
const (
	RecipEligible = "eligible"
	RecipPending  = "pending"
	RecipBlocked  = "blocked"
)

// UnterhaltPerson is one recipient's part of a group result.
type UnterhaltPerson struct {
	ID     uuid.UUID
	State  string
	Reason string // relation | kindergeld | assets | erwerb | country | birth_year | no_payments
	// FromMonth is the first month counted (0 = none), Months how many.
	FromMonth int
	Months    int
	Paid      decimal.Decimal // payments attributed to the person
	Hoechst   decimal.Decimal // incl. KV/PV
	Income    decimal.Decimal // own income of the months supported (after Pauschalen)
}

// UnterhaltGroup is the result of one household of supported persons.
type UnterhaltGroup struct {
	Key           uuid.UUID // the lead recipient (smallest id) identifies the group
	Persons       []UnterhaltPerson
	Size          int
	Laendergruppe int
	Paid          decimal.Decimal // counted transfers to the household in the year
	Excluded      decimal.Decimal // cash and e-wallet payments left out (§33a Abs. 1 S. 12)
	ExcludedCash  bool
	PaidEligible  decimal.Decimal
	Hoechst       decimal.Decimal
	Free          decimal.Decimal
	Reduction     decimal.Decimal
	CoShare       decimal.Decimal // the owner's share of the cap (1 without other supporters)
	Cap           decimal.Decimal
	Deductible    decimal.Decimal // before the Opfergrenze
	Final         decimal.Decimal // after the Opfergrenze
	Transactions  []uuid.UUID
	Pending       bool // some answer is missing (relation, assets, country, birth year, net income)
	// NetMissing: the owner's net income is unknown, so the Opfergrenze cannot be applied; the
	// amount is not moved into the return until it is known (BMF Allgemein Rn. 16, 23).
	NetMissing bool
}

// UnterhaltResult is the calculation of the owner's year.
type UnterhaltResult struct {
	Groups      []UnterhaltGroup
	NetIncome   *decimal.Decimal
	OpferPct    decimal.Decimal
	OpferCap    *decimal.Decimal // nil = not known
	OpferCapped bool
	NetMissing  bool            // the Opfergrenze is mandatory but the net income is unknown
	Total       decimal.Decimal // Σ Final
}

// Group returns the group a recipient belongs to.
func (r UnterhaltResult) Group(id uuid.UUID) (UnterhaltGroup, bool) {
	for _, g := range r.Groups {
		for _, p := range g.Persons {
			if p.ID == id {
				return g, true
			}
		}
	}
	return UnterhaltGroup{}, false
}

var twelve = decimal.NewFromInt(12)

// RegelaltersgrenzeMonth is the first month of year in which a person born in birthYear has
// reached the Regelaltersgrenze (§235 Abs. 2 SGB VI: 65 years for 1946 and earlier, then one month
// more per year of birth up to 1958, two months more per year from 1959, 67 years from 1964). The
// birth month is unknown, so December is assumed: the limit is reached as late as possible. 1 = the
// whole year, 13 = not in this year.
func RegelaltersgrenzeMonth(birthYear, year int) int {
	if birthYear <= 0 {
		return 13
	}
	extra := 0
	switch {
	case birthYear >= 1964:
		extra = 24
	case birthYear >= 1959:
		extra = 12 + (birthYear-1958)*2
	case birthYear >= 1947:
		extra = birthYear - 1946
	}
	// Born in December birthYear: the limit is reached in December birthYear+65 plus extra months;
	// the pension law counts from the month after, which is what "reached" means here.
	reached := (birthYear+65)*12 + 11 + extra + 1 // months since year 0, 0-based month index
	start := year * 12
	switch {
	case reached <= start:
		return 1
	case reached > start+11:
		return 13
	}
	return reached - start + 1
}

// ComputeUnterhalt runs the calculation for the confirmed recipients.
func ComputeUnterhalt(in UnterhaltInput) UnterhaltResult {
	p := in.Params
	res := UnterhaltResult{NetIncome: in.NetIncome}
	groups := map[string][]UnterhaltRecipient{}
	var order []string
	for _, r := range in.Recipients {
		if r.Status != RecipientConfirmed {
			continue
		}
		k := r.HouseholdGroup
		if k == "" {
			k = "id:" + r.ID.String()
		}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	slices.Sort(order)
	for _, k := range order {
		if g, ok := computeGroup(in, p, groups[k]); ok {
			res.Groups = append(res.Groups, g)
		}
	}
	slices.SortFunc(res.Groups, func(a, b UnterhaltGroup) int { return compareUUID(a.Key, b.Key) })

	var sum decimal.Decimal
	for _, g := range res.Groups {
		sum = sum.Add(g.Deductible)
	}
	for i := range res.Groups {
		res.Groups[i].Final = res.Groups[i].Deductible
	}
	if in.NetIncome == nil && !in.Assume && sum.IsPositive() {
		// Without a Bedarfsgemeinschaft the Opfergrenze always applies (BMF Allgemein Rn. 16, 23):
		// an unknown net income blocks the amount instead of leaving it uncapped.
		res.NetMissing = true
		for i := range res.Groups {
			if res.Groups[i].Deductible.IsPositive() {
				res.Groups[i].Pending, res.Groups[i].NetMissing = true, true
			}
		}
	}
	if in.NetIncome != nil {
		pct, cap := Opfergrenze(p, *in.NetIncome, in.Married, in.Children)
		res.OpferPct, res.OpferCap = pct, &cap
		if sum.GreaterThan(cap) {
			res.OpferCapped = true
			// The cap applies to the sum; each household keeps its share of it.
			for i := range res.Groups {
				if sum.IsPositive() {
					res.Groups[i].Final = res.Groups[i].Deductible.Mul(cap).Div(sum).Floor()
				}
			}
		}
	}
	for _, g := range res.Groups {
		res.Total = res.Total.Add(g.Final)
	}
	return res
}

// Opfergrenze is the percentage and the cap of the owner's net income (BMF Allgemein Rn. 23):
// 1 % per full 500 €, at most 50 %, minus 5 points for the spouse and each child, at most 25.
func Opfergrenze(p UnterhaltParams, net decimal.Decimal, married bool, children int) (decimal.Decimal, decimal.Decimal) {
	if !net.IsPositive() {
		return decimal.Zero, decimal.Zero
	}
	steps := net.Div(p.OpferStep.Value).Floor()
	pct := decimal.Min(steps.Mul(p.OpferPerStep.Value), p.OpferMax.Value)
	cuts := int64(children)
	if married {
		cuts++
	}
	cut := decimal.Min(p.OpferCut.Value.Mul(decimal.NewFromInt(cuts)), p.OpferCutMax.Value)
	pct = decimal.Max(decimal.Zero, pct.Sub(cut))
	return pct, net.Mul(pct).Div(decimal.NewFromInt(100)).Floor()
}

func compareUUID(a, b uuid.UUID) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// countedPayment reports whether a payment counts (§33a Abs. 1 S. 12 from VZ 2025).
func countedPayment(p UnterhaltParams, pay UnterhaltPayment) bool {
	if pay.Excluded {
		return false
	}
	if p.CashExcluded && (pay.Channel == ChannelCash || pay.Channel == ChannelEWallet) {
		return false
	}
	return true
}

func computeGroup(in UnterhaltInput, p UnterhaltParams, members []UnterhaltRecipient) (UnterhaltGroup, bool) {
	slices.SortFunc(members, func(a, b UnterhaltRecipient) int { return compareUUID(a.ID, b.ID) })
	g := UnterhaltGroup{Key: members[0].ID, Size: len(members), CoShare: decimal.NewFromInt(1)}
	ids := map[uuid.UUID]bool{}
	for _, m := range members {
		ids[m.ID] = true
		if m.HouseholdSize > g.Size {
			g.Size = m.HouseholdSize
		}
	}
	// The household's transfers of the year, by date.
	type pay struct {
		month  int
		amount decimal.Decimal
	}
	var pays []pay
	for _, pm := range in.Payments {
		if !ids[pm.RecipientID] || pm.BookingDate.Year() != in.Year {
			continue
		}
		if !countedPayment(p, pm) {
			if !pm.Excluded {
				g.Excluded = g.Excluded.Add(pm.AmountEUR)
				g.ExcludedCash = g.ExcludedCash || pm.Channel == ChannelCash
			}
			continue
		}
		pays = append(pays, pay{int(pm.BookingDate.Month()), pm.AmountEUR})
		g.Paid = g.Paid.Add(pm.AmountEUR)
		if pm.TransactionID != nil {
			g.Transactions = append(g.Transactions, *pm.TransactionID)
		}
	}
	if g.Paid.IsZero() && g.Excluded.IsZero() {
		return g, false
	}
	slices.SortFunc(pays, func(a, b pay) int { return a.month - b.month })

	// KV/PV is earmarked for its person; the rest goes per head (Rn. 21).
	var kvAll, coPayers decimal.Decimal
	for _, m := range members {
		y := in.Years[m.ID]
		kvAll = kvAll.Add(y.KVPVEUR)
		coPayers = coPayers.Add(y.CoPayersEUR)
	}
	kvAll = decimal.Min(kvAll, g.Paid)
	// Share kvAll out person by person, so the earmarked parts never add up to more than was paid.
	kvOf := map[uuid.UUID]decimal.Decimal{}
	kvLeft := kvAll
	for _, m := range members {
		k := decimal.Min(in.Years[m.ID].KVPVEUR, kvLeft)
		kvOf[m.ID], kvLeft = k, kvLeft.Sub(k)
	}
	restShare := decimal.Zero // the part of each euro left for the heads after KV/PV
	if g.Paid.IsPositive() {
		restShare = g.Paid.Sub(kvAll).Div(g.Paid)
	}
	size := decimal.NewFromInt(int64(g.Size))

	lg := 0
	for _, m := range members {
		mg := m.Laendergruppe
		if mg == 0 {
			mg = p.Laendergruppe(m.Country)
		}
		lg = max(lg, mg)
	}
	g.Laendergruppe = lg
	factorGroup := lg
	if lg == 0 && in.Assume {
		// A potential with the country unanswered: the IBAN's country, else ½ (as R085), never the
		// full amount of Ländergruppe 1.
		for _, m := range members {
			factorGroup = max(factorGroup, p.Laendergruppe(m.IBANCountry))
		}
		if factorGroup == 0 {
			factorGroup = 3
		}
	}
	factor := LaendergruppeFactor(factorGroup)

	// Coverage of each payment month: a transfer covers the months until the next one, the last one
	// the rest of the year (Rn. 24–28).
	type cover struct {
		month, until int // [month, until)
		amount       decimal.Decimal
	}
	var covers []cover
	for _, pm := range pays {
		if n := len(covers); n > 0 && covers[n-1].month == pm.month {
			covers[n-1].amount = covers[n-1].amount.Add(pm.amount)
			continue
		}
		covers = append(covers, cover{month: pm.month, amount: pm.amount})
	}
	for i := range covers {
		covers[i].until = 13
		if i+1 < len(covers) {
			covers[i].until = covers[i+1].month
		}
	}

	// Own income is pooled only within a couple (BMF Ausland example 12: parents who are spouses);
	// persons of different generations in one household are reduced one by one (§33a Abs. 1 S. 5).
	type pool struct{ income, free decimal.Decimal }
	pools := map[Relation]*pool{}
	var poolOrder []Relation
	for _, m := range members {
		y := in.Years[m.ID]
		person := UnterhaltPerson{ID: m.ID}
		state, reason, from := recipientState(in, p, m, lg)
		person.State, person.Reason = state, reason
		if state == RecipPending {
			g.Pending = true
		}
		counts := state == RecipEligible || (state == RecipPending && in.Assume)
		if counts && len(covers) > 0 && from <= 12 {
			// From the first transfer, but not before the month the person may be supported; an
			// earlier transfer still covers the months after it until the next one (Rn. 26, 28).
			person.FromMonth = max(covers[0].month, from)
		}
		if person.FromMonth > 0 {
			person.Months = 13 - person.FromMonth
			kv := kvOf[m.ID]
			var share decimal.Decimal
			for _, cv := range covers {
				n := cv.until - max(cv.month, person.FromMonth)
				if n <= 0 {
					continue
				}
				share = share.Add(cv.amount.Mul(decimal.NewFromInt(int64(n))).Div(decimal.NewFromInt(int64(cv.until - cv.month))))
			}
			person.Paid = kv.Add(share.Mul(restShare).Div(size)).Round(2)
			months := decimal.NewFromInt(int64(person.Months))
			person.Hoechst = p.Hoechstbetrag.Value.Mul(factor).Mul(months).Div(twelve).Ceil().Add(kv)
			person.Income = ownIncome(p, in.ANP, y).Mul(months).Div(twelve).Floor()
			g.PaidEligible = g.PaidEligible.Add(person.Paid)
			g.Hoechst = g.Hoechst.Add(person.Hoechst)
			free := p.Anrechnungsfrei.Value.Mul(factor).Mul(months).Div(twelve)
			g.Free = g.Free.Add(free)
			pk := m.Relation // two parents, two parents-in-law, two grandparents: a couple
			if pools[pk] == nil {
				pools[pk] = &pool{}
				poolOrder = append(poolOrder, pk)
			}
			pools[pk].income = pools[pk].income.Add(person.Income)
			pools[pk].free = pools[pk].free.Add(free)
		} else if counts {
			person.Reason = "no_payments"
		}
		g.Persons = append(g.Persons, person)
	}
	g.Free = g.Free.Round(2)
	for _, k := range poolOrder {
		g.Reduction = g.Reduction.Add(decimal.Max(decimal.Zero, pools[k].income.Sub(pools[k].free.Round(2))))
	}
	g.Reduction = g.Reduction.Round(2)
	cap := decimal.Max(decimal.Zero, g.Hoechst.Sub(g.Reduction))
	if coPayers.IsPositive() && g.PaidEligible.IsPositive() {
		g.CoShare = g.PaidEligible.Div(g.PaidEligible.Add(coPayers))
		cap = cap.Mul(g.CoShare)
	}
	g.Cap = cap.Round(2)
	g.Deductible = decimal.Min(g.PaidEligible, g.Cap).Round(2)
	return g, true
}

// recipientState decides whether a person counts and from which month (1 = all year).
func recipientState(in UnterhaltInput, p UnterhaltParams, r UnterhaltRecipient, lg int) (state, reason string, from int) {
	switch {
	case r.Relation == RelUnknown:
		return RecipPending, "relation", 1
	case !r.Relation.Eligible():
		return RecipBlocked, "relation", 0
	case r.Kindergeld:
		return RecipBlocked, "kindergeld", 0
	case r.AssetsOK != nil && !*r.AssetsOK:
		return RecipBlocked, "assets", 0
	}
	from = 1
	domestic := r.Country == "DE"
	if !domestic && r.Exemption == ExemptNone {
		// Erwerbsobliegenheit is checked for every recipient abroad (Rn. 10).
		if r.BirthYear == 0 {
			return RecipPending, "birth_year", 1
		}
		from = RegelaltersgrenzeMonth(r.BirthYear, in.Year)
		if from > 12 {
			return RecipBlocked, "erwerb", 0
		}
	}
	switch {
	case lg == 0:
		return RecipPending, "country", from
	case r.AssetsOK == nil:
		return RecipPending, "assets", from
	}
	return RecipEligible, "", from
}

// ownIncome is the recipient's Einkünfte und Bezüge of the year after the flat deductions (BMF
// Ausland Rn. 30–32, example 12): a pension less 102 € and 180 €, wages less the
// Arbeitnehmer-Pauschbetrag, business income as stated, other Bezüge less 180 €. The Ländergruppe
// does not cut these flat amounts.
func ownIncome(p UnterhaltParams, anp decimal.Decimal, y UnterhaltYear) decimal.Decimal {
	inc := y.IncomeEUR
	switch y.IncomeKind {
	case IncomePension:
		inc = inc.Sub(p.WKPauschRente.Value).Sub(p.Kostenpauschale.Value)
	case IncomeWages:
		inc = inc.Sub(anp)
	case IncomeOther:
		inc = inc.Sub(p.Kostenpauschale.Value)
	case IncomeNone:
		inc = decimal.Zero
	}
	return decimal.Max(decimal.Zero, inc)
}

// unterhaltNetIncome is the owner's verfügbares Nettoeinkommen from the calculation input (BMF
// Allgemein Rn. 17–20): wages less Lohnsteuer, Soli, church tax, the employee's social insurance and
// the Werbungskosten (at least the Arbeitnehmer-Pauschbetrag), plus capital income less the tax
// withheld on it. Tax refunds and tax-free income are not known here; the owner may state the
// figure instead (UnterhaltSettings.NetIncomeEUR).
func unterhaltNetIncome(pi PersonInput, pr PersonResult) decimal.Decimal {
	kv, pv := pi.ownKVPVLStB() // a Firmenzahler's Nr. 25/26 holds the employer's half too
	net := pi.Gross.Sub(pi.LohnsteuerPaid).Sub(pi.SoliPaid).Sub(pi.KiStPaid).
		Sub(pi.RVEmployee).Sub(kv).Sub(pv).Sub(pi.AVEmployee).Sub(pr.WK)
	capital := decimal.Max(decimal.Zero, pi.CapitalIncome).Sub(pi.CapitalKapESt).Sub(pi.CapitalSoli).Sub(pi.CapitalKiSt)
	return decimal.Max(decimal.Zero, net.Add(decimal.Max(decimal.Zero, capital))).Round(2)
}
