package invest

import (
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// KAP checks beyond the figures (roadmap T19, T21, T22): the Vorabpauschale per fund (computed and
// to declare for a foreign broker, recomputed against a domestic broker's figure, forecast for the
// running year), loss pots a Verlustbescheinigung would move into this year's return, and the split
// of the Sparer-Pauschbetrag over the domestic brokers' Freistellungsaufträge. All of it is pure
// over replayed ledgers; Income attaches it to the report and the tax port.

// abgeltungRate is Abgeltungsteuer with Soli (25 % × 1.055), without Kirchensteuer: for estimates.
var abgeltungRate = decimal.RequireFromString("0.26375")

// vpTolerance: a reported Vorabpauschale within max(1 €, 5 %) of the recomputation is fine (the
// broker's prices are its own, ours are marks).
var (
	vpToleranceAbs = decimal.NewFromInt(1)
	vpToleranceRel = decimal.RequireFromString("0.05")
)

// VorabpauschaleChecks returns the year's Vorabpauschale checks (see port.VorabpauschaleCheck) and
// marks a domestic broker's mismatches as warnings. now decides which year is running.
func (l *Ledger) VorabpauschaleChecks(year int, now time.Time) []port.VorabpauschaleCheck {
	y := l.Year(year)
	var out []port.VorabpauschaleCheck
	check := func(d VPDetail, status string, reported *decimal.Decimal) port.VorabpauschaleCheck {
		params, _ := ParamsFor(d.ForYear)
		tf := d.Category.Teilfreistellung()
		taxable := d.Amount.Mul(decimal.NewFromInt(1).Sub(tf)).Round(2)
		return port.VorabpauschaleCheck{ISIN: d.ISIN, Name: d.Name, Category: d.Category, ForYear: d.ForYear, Status: status,
			Basiszins: d.Basiszins, BasiszinsVerified: params.BasiszinsVerified, Computed: d.Amount, Reported: reported,
			Teilfreistellung: tf, Taxable: taxable, Tax: taxable.Mul(abgeltungRate).Round(2)}
	}
	if l.account.Domestic {
		for _, id := range l.order {
			d, ok := y.vpExpected[id]
			if !ok {
				continue
			}
			rep, hasRep := y.vpReported[id]
			r := rep.Round(2)
			switch {
			case hasRep:
				diff := rep.Sub(d.Amount).Abs()
				if diff.LessThanOrEqual(decimal.Max(vpToleranceAbs, d.Amount.Mul(vpToleranceRel))) {
					out = append(out, check(d, port.VPOK, &r))
					continue
				}
				y.warnings[fmt.Sprintf("vp_mismatch:%s:%d", d.ISIN, d.ForYear)] = true
				out = append(out, check(d, port.VPMismatch, &r))
			case d.Amount.GreaterThan(vpToleranceAbs) && len(y.Evidence) > 0 && !now.Before(vpBookedBy(year)):
				// Only when the year's data is there at all (no events: nothing imported yet) and the
				// broker has had January to book it (a dividend of 2 January is no proof it is missing).
				y.warnings[fmt.Sprintf("vp_not_reported:%s:%d", d.ISIN, d.ForYear)] = true
				zero := decimal.Zero
				out = append(out, check(d, port.VPNotReported, &zero))
			}
		}
	} else {
		for _, d := range y.VP {
			out = append(out, check(d, port.VPSelfDeclare, nil))
		}
	}
	if year == now.Year() {
		if params, ok := ParamsFor(year); ok {
			for _, id := range l.order {
				h := l.holdings[id]
				if !h.inst.Kind.IsFund() || !h.qty().IsPositive() {
					continue
				}
				if d, ok := l.vpDetail(h, year, params, true); ok {
					out = append(out, check(d, port.VPForecast, nil))
				}
			}
		}
	}
	return out
}

// vpBookedBy is when a domestic broker has surely booked the Vorabpauschale accruing on the first
// working day of year (brokers book it during January).
func vpBookedBy(year int) time.Time { return time.Date(year, 2, 1, 0, 0, 0, 0, time.UTC) }

// incomeBalances are one account's pots for the loss and exemption checks.
type incomeBalances struct {
	stockLoss   decimal.Decimal // share losses not offset at this broker
	generalLoss decimal.Decimal // other losses not offset at this broker
	stockGain   decimal.Decimal // net share gains
	income      decimal.Decimal // positive taxable income after netting (incl. funds after Teilfreistellung)
}

func balances(a port.AccountIncome) incomeBalances {
	if st := a.Statement; st != nil {
		b := incomeBalances{stockLoss: st.StockLosses, generalLoss: st.OtherLosses,
			stockGain: decimal.Max(st.StockGains, decimal.Zero), income: decimal.Max(st.CapitalIncome, decimal.Zero)}
		return b
	}
	l := a.Lines
	stocks := l.StockGains.Sub(l.StockLosses)
	general := l.Dividends.Add(l.Interest).Add(l.OtherGains).Sub(l.OtherLosses)
	for _, f := range l.Funds {
		general = general.Add(f.TaxableAfterExemption)
	}
	if general.IsNegative() && stocks.IsPositive() {
		// A bank offsets general losses against share gains too (not the reverse).
		use := decimal.Min(general.Neg(), stocks)
		general, stocks = general.Add(use), stocks.Sub(use)
	}
	return incomeBalances{stockLoss: decimal.Max(stocks.Neg(), decimal.Zero), generalLoss: decimal.Max(general.Neg(), decimal.Zero),
		stockGain: decimal.Max(stocks, decimal.Zero),
		income:    decimal.Max(general, decimal.Zero).Add(decimal.Max(stocks, decimal.Zero))}
}

// lossCertificateDeadline is 15 December of the year (§43a (3) S. 4 EStG).
func lossCertificateDeadline(year int) time.Time {
	return time.Date(year, 12, 15, 0, 0, 0, 0, time.UTC)
}

// lossCertificates finds domestic loss pots that gains at other accounts of the household could
// absorb in this year's return (jointly assessed spouses offset each other's capital income). The
// gains are one pool: share pots take share gains first, then general pots take what income is
// left, so two loss pots never both count the same gains.
func lossCertificates(year int, accounts []port.AccountIncome, now time.Time) []port.LossCertificateHint {
	stockAvail := make([]decimal.Decimal, len(accounts))
	incomeAvail := make([]decimal.Decimal, len(accounts))
	bal := make([]incomeBalances, len(accounts))
	for i, a := range accounts {
		bal[i] = balances(a)
		stockAvail[i], incomeAvail[i] = bal[i].stockGain, bal[i].income
	}
	deadline := lossCertificateDeadline(year)
	var out []port.LossCertificateHint
	for _, pot := range []string{"stock", "general"} {
		for i, a := range accounts {
			if !a.Domestic {
				continue
			}
			loss := bal[i].stockLoss
			if pot == "general" {
				loss = bal[i].generalLoss
			}
			if !loss.IsPositive() {
				continue
			}
			vis := a.Visibility
			need := loss
			for j, o := range accounts {
				if j == i || !need.IsPositive() {
					continue
				}
				avail := incomeAvail[j]
				if pot == "stock" {
					avail = decimal.Min(stockAvail[j], incomeAvail[j])
				}
				take := decimal.Min(need, avail)
				if !take.IsPositive() {
					continue
				}
				need = need.Sub(take)
				incomeAvail[j] = incomeAvail[j].Sub(take)
				if pot == "stock" {
					stockAvail[j] = stockAvail[j].Sub(take)
				}
				// Share gains are part of the income: what is left of them never exceeds it.
				stockAvail[j] = decimal.Min(stockAvail[j], incomeAvail[j])
				if o.Visibility == scope.Private {
					vis = scope.Private
				}
			}
			use := loss.Sub(need).Round(2)
			if !use.IsPositive() {
				continue
			}
			out = append(out, port.LossCertificateHint{AccountID: a.AccountID, OwnerID: a.OwnerID, Label: a.Label, Pot: pot,
				Loss: loss.Round(2), Offsettable: use, TaxEffect: use.Mul(abgeltungRate).Round(2), Deadline: deadline,
				DeadlinePassed: now.After(deadline.Add(24 * time.Hour)), Visibility: vis})
		}
	}
	return out
}

// exemptionRound is the step suggestions are rounded to (orders are usually whole tens).
var exemptionRound = decimal.NewFromInt(10)

// exemptionPlan checks the year's Freistellungsaufträge and splits the allowance over the domestic
// accounts by their expected income (expected[i] belongs to accounts[i]).
func exemptionPlan(year int, accounts []port.AccountIncome, expected []decimal.Decimal, now time.Time) *port.ExemptionPlan {
	params, ok := ParamsFor(year)
	if !ok {
		params, _ = ParamsFor(2026)
	}
	people := map[uuid.UUID]bool{}
	joint := false
	var idx []int
	for i, a := range accounts {
		people[a.OwnerID] = true
		if a.Domestic {
			idx = append(idx, i)
			joint = joint || a.ExemptionJoint
		}
	}
	if len(idx) == 0 {
		return nil
	}
	joint = joint || len(people) >= 2
	allowance := params.SparerPauschbetrag
	if joint {
		allowance = allowance.Mul(decimal.NewFromInt(2))
	}
	plan := &port.ExemptionPlan{Year: year, Allowance: allowance, Joint: joint, Applicable: year >= now.Year(),
		Visibility: scope.Household}
	totalExp := decimal.Zero
	exhaustedWithheld := decimal.Zero
	for _, i := range idx {
		a := accounts[i]
		e := decimal.Max(expected[i], decimal.Zero).Round(2)
		plan.Accounts = append(plan.Accounts, port.ExemptionAllocation{AccountID: a.AccountID, OwnerID: a.OwnerID, Label: a.Label,
			Current: a.ExemptionOrder, Joint: a.ExemptionJoint, Used: a.ExemptionUsed, Withheld: a.Withheld.Total, Expected: e})
		plan.Ordered = plan.Ordered.Add(a.ExemptionOrder)
		plan.Used = plan.Used.Add(a.ExemptionUsed)
		totalExp = totalExp.Add(e)
		if a.Visibility == scope.Private {
			plan.Visibility = scope.Private
		}
		if a.Withheld.Total.IsPositive() && a.ExemptionUsed.GreaterThanOrEqual(a.ExemptionOrder) {
			exhaustedWithheld = exhaustedWithheld.Add(a.Withheld.Total)
		}
	}
	plan.OverAllowance = plan.Ordered.GreaterThan(allowance)
	if unused := allowance.Sub(plan.Used); unused.IsPositive() && exhaustedWithheld.IsPositive() {
		plan.TaxOnUnused = decimal.Min(exhaustedWithheld, unused.Mul(abgeltungRate)).Round(2)
	}
	allocate(plan.Accounts, allowance, totalExp)
	for _, al := range plan.Accounts {
		if al.Suggested.Sub(al.Current).Abs().GreaterThanOrEqual(decimal.NewFromInt(50)) {
			plan.NeedsChange = true
		}
	}
	plan.NeedsChange = plan.NeedsChange || plan.OverAllowance
	return plan
}

// allocate fills Suggested: every account its expected income (rounded up to 10 €) when the
// allowance covers all of it, else a share proportional to it; what is left goes to the account
// with the largest expected income. Without any income the orders stay as filed (scaled down to
// the allowance when they exceed it).
func allocate(as []port.ExemptionAllocation, allowance, totalExp decimal.Decimal) {
	if len(as) == 0 {
		return
	}
	largest := 0
	for i, a := range as {
		if a.Expected.GreaterThan(as[largest].Expected) {
			largest = i
		}
	}
	if !totalExp.IsPositive() {
		ordered := decimal.Zero
		for _, a := range as {
			ordered = ordered.Add(a.Current)
		}
		for i := range as {
			as[i].Suggested = as[i].Current
			if ordered.GreaterThan(allowance) {
				as[i].Suggested = as[i].Current.Mul(allowance).Div(ordered).Floor()
			}
		}
		return
	}
	sum := decimal.Zero
	if totalExp.LessThanOrEqual(allowance) {
		for i, a := range as {
			as[i].Suggested = a.Expected.Div(exemptionRound).Ceil().Mul(exemptionRound)
			sum = sum.Add(as[i].Suggested)
		}
	}
	if sum.IsZero() || sum.GreaterThan(allowance) {
		sum = decimal.Zero
		for i, a := range as {
			as[i].Suggested = a.Expected.Mul(allowance).Div(totalExp).Floor()
			sum = sum.Add(as[i].Suggested)
		}
	}
	as[largest].Suggested = as[largest].Suggested.Add(allowance.Sub(sum))
}

// advise attaches the cross-account checks to a report: loss certificate hints and the exemption
// plan, with their warning codes on the accounts concerned.
func advise(rep *IncomeReport, now time.Time) {
	incomes := make([]port.AccountIncome, len(rep.Accounts))
	expected := make([]decimal.Decimal, len(rep.Accounts))
	for i, r := range rep.Accounts {
		incomes[i], expected[i] = r.Income, r.Expected
	}
	rep.LossCertificates = lossCertificates(rep.Year, incomes, now)
	rep.Exemption = exemptionPlan(rep.Year, incomes, expected, now)
	addWarning := func(id uuid.UUID, code string) {
		for i := range rep.Accounts {
			if rep.Accounts[i].Account.ID == id && !slices.Contains(rep.Accounts[i].Income.Warnings, code) {
				w := append(slices.Clone(rep.Accounts[i].Income.Warnings), code)
				slices.Sort(w)
				rep.Accounts[i].Income.Warnings = w
			}
		}
	}
	// A warning code on an account has the account's visibility: it may only be derived from what
	// that visibility shows, else a shared account's code would reveal private gains or orders.
	shownWith := func(id uuid.UUID, v scope.Visibility) bool {
		if v == scope.Household {
			return true
		}
		for _, r := range rep.Accounts {
			if r.Account.ID == id {
				return r.Account.Visibility == scope.Private
			}
		}
		return false
	}
	for _, h := range rep.LossCertificates {
		if !h.DeadlinePassed && shownWith(h.AccountID, h.Visibility) {
			addWarning(h.AccountID, fmt.Sprintf("verlustbescheinigung:%d", rep.Year))
		}
	}
	if p := rep.Exemption; p != nil && p.OverAllowance {
		for _, a := range p.Accounts {
			if a.Current.IsPositive() && shownWith(a.AccountID, p.Visibility) {
				addWarning(a.AccountID, "fsa_over_allowance")
			}
		}
	}
}
