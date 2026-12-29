package tax

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The small tax checks (ARCHITECTURE.md §9.64, research3 backlog «For later» items 5, 8, 9, 10):
//
//   - R110 bAV employer subsidy: the payslips' Entgeltumwandlung against the employer's bAV lines —
//     at least 15 % of the converted wage while the employer saves social insurance on it (§1a Abs. 1a
//     BetrAVG), and the consumer centres' «below about 20 % rarely pays off».
//   - R111 Lohnsteuer-Ermäßigung: the Freibetrag §39a would give (Werbungskosten above the
//     Arbeitnehmer-Pauschbetrag, Sonderausgaben above 36 €, agB incl. Unterhalt, 4 × §35a), the 600 €
//     Antragsgrenze and the 30.11. deadline, per spouse.
//   - R112 Freistellungsauftrag split: 1,000 € (spouses 2,000 € jointly) across the domestic banks and
//     brokers by this year's income there; foreign brokers (IBKR) take no Freistellungsauftrag.
//   - R113 Kirchensteuer withheld while the person has no denomination set (and the reverse).
//
// Each is a pure function of the RuleContext; the checks view (rules_small_http.go) shows the same
// figures. Findings derived from private facts stay private (Draft.Private).

func smallRules() []Rule {
	return []Rule{
		{"R110", ruleBAVSubsidy},
		{"R111", ruleFreibetrag39a},
		{"R112", ruleFSASplit},
		{"R113", ruleChurchTax},
	}
}

// smallRuleVariants lists every variant the rules above produce (TestTextsComplete).
var smallRuleVariants = map[string][]string{
	"R110": {"none", "below", "low"},
	"R111": {"current", "next", "below_limit"},
	"R112": {"reallocate", "plan"},
	"R113": {"wage", "capital", "not_withheld"},
}

func eurs(d decimal.Decimal) string { return d.Round(2).StringFixed(2) }

// wholeEUR is a locale-neutral amount inside a list param («1234 €»).
func wholeEUR(d decimal.Decimal) string { return d.Round(0).String() + " €" }

// --- R110: bAV employer subsidy ---

// BAV check statuses.
const (
	BAVOK        = "ok"
	BAVNone      = "none"       // no employer bAV line on the payslips although one is due
	BAVBelow     = "below"      // less than the §1a Abs. 1a subsidy
	BAVLow       = "low"        // the subsidy is paid but below the ~20 % rule of thumb
	BAVNoSavings = "no_savings" // wage above the BBG RV: the employer saves nothing, no duty
)

// BAVCheck is one person's Entgeltumwandlung at one employer in the year.
type BAVCheck struct {
	PersonID   uuid.UUID
	Person     string
	Employer   string
	Months     int
	Conversion decimal.Decimal // the employee's Entgeltumwandlung
	EmployerAt decimal.Decimal // the employer's bAV lines on the payslips
	DueRate    decimal.Decimal // 15 %, 10.6 % above the BBG KV, 0 above the BBG RV
	Due        decimal.Decimal // the minimum subsidy
	Shortfall  decimal.Decimal
	Ratio      decimal.Decimal // EmployerAt / Conversion
	Status     string
	Visibility scope.Visibility
}

// coveredMonths is how many months of the year a wage summary covers (12 when it does not say).
func coveredMonths(w WageSummary) int {
	n := len(w.PayslipMonths)
	for _, s := range w.CertificateSpans {
		n += s.To - s.From + 1
	}
	if n <= 0 || n > 12 {
		return 12
	}
	return n
}

// BAVChecks are the year's bAV checks: every employer whose payslips show an Entgeltumwandlung.
func (c *RuleContext) BAVChecks() []BAVCheck {
	sp, ok := SmallParamsFor(c.Year.Year)
	bp, okB := BescheidParamsFor(c.Year.Year)
	if !ok || !okB {
		return nil
	}
	var out []BAVCheck
	for _, w := range c.Facts.Wages {
		if !w.BAVChecked.IsPositive() || w.BAVMonths == 0 {
			continue // no payslip the layout parser read: the employer's line is unknown, no verdict
		}
		p, _ := c.Person(w.UserID)
		months := coveredMonths(w)
		share := decimal.NewFromInt(int64(months)).Div(decimal.NewFromInt(12))
		// The wage before the conversion: line 3 and the Steuer-Brutto leave it out, a Gesamt-Brutto
		// month still holds it (BAVInGross), as in reports' payroll lines.
		before := w.Gross.Add(w.BAV).Sub(w.BAVInGross)
		conv := w.BAVChecked
		ch := BAVCheck{PersonID: w.UserID, Person: p.DisplayName, Employer: employerName(w.Employer), Months: w.BAVMonths,
			Conversion: conv.Round(2), EmployerAt: w.BAVEmployer.Round(2), Visibility: w.Visibility}
		switch {
		case before.GreaterThan(bp.BBGRV.Value.Mul(share)):
			ch.DueRate = decimal.Zero
		case before.GreaterThan(bp.BBGKV.Value.Mul(share)):
			ch.DueRate = decimal.Min(sp.BAVSubsidyRate.Value, sp.BAVEmployerRVAV.Value)
		default:
			ch.DueRate = sp.BAVSubsidyRate.Value
		}
		svFree := decimal.Min(conv, sp.BAVSVFreeRate.Value.Mul(bp.BBGRV.Value))
		ch.Due = svFree.Mul(ch.DueRate).Round(2)
		ch.Ratio = w.BAVEmployer.Div(conv).Round(4)
		ch.Shortfall = decimal.Max(decimal.Zero, ch.Due.Sub(ch.EmployerAt))
		switch {
		case !ch.Due.IsPositive() && !ch.EmployerAt.IsPositive():
			ch.Status = BAVNoSavings
		case !ch.EmployerAt.IsPositive():
			ch.Status = BAVNone
		case ch.Shortfall.GreaterThan(decimal.NewFromInt(1)):
			ch.Status = BAVBelow
		case ch.Ratio.LessThan(sp.BAVWorthRate.Value):
			ch.Status = BAVLow
		default:
			ch.Status = BAVOK
		}
		out = append(out, ch)
	}
	return out
}

func pct(d decimal.Decimal) string { return d.Mul(decimal.NewFromInt(100)).Round(1).String() }

func ruleBAVSubsidy(c *RuleContext) []Draft {
	sp, ok := SmallParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	var out []Draft
	for _, ch := range c.BAVChecks() {
		var sev Severity
		switch ch.Status {
		case BAVNone:
			sev = SevHint
		case BAVBelow:
			sev = SevWarn
		case BAVLow:
			sev = SevInfo
		default:
			continue
		}
		out = append(out, Draft{Key: ch.PersonID.String() + "|" + strings.ToLower(ch.Employer), Variant: ch.Status,
			Severity: sev, Form: FormN, Person: uid(ch.PersonID), Private: private(ch.Visibility),
			Params: map[string]string{"person": ch.Person, "employer": ch.Employer, "conversion_eur": eurs(ch.Conversion),
				"employer_eur": eurs(ch.EmployerAt), "due_eur": eurs(ch.Due), "shortfall_eur": eurs(ch.Shortfall),
				"ratio": pct(ch.Ratio), "rate": pct(ch.DueRate), "worth": pct(sp.BAVWorthRate.Value), "months": strconv.Itoa(ch.Months)},
			Cites: []Citation{lawCite(srcBetrAVG1a), lawCite(srcBetrAVG26a), lawCite(srcBetrAVG19), lawCite(srcSvEV1Nr9),
				paramCite("bAV-Zuschuss Faustregel", sp.BAVWorthRate)}})
	}
	return out
}

// --- R111: Lohnsteuer-Ermäßigung (Freibetrag §39a) ---

// FreibetragPerson is one spouse's share of the projected Freibetrag.
type FreibetragPerson struct {
	PersonID uuid.UUID
	Person   string
	WKOver   decimal.Decimal // Nr. 1: Werbungskosten above the Arbeitnehmer-Pauschbetrag
	Share    decimal.Decimal // half of Nr. 2–5 for two earning spouses, all of it for a sole earner (§39a Abs. 3)
	Total    decimal.Decimal
	Monthly  decimal.Decimal // Total spread over the months after the application
	// NetMonthly estimates the extra net pay a month (Total × the marginal rate ÷ months).
	NetMonthly decimal.Decimal
}

// FreibetragProjection is the Freibetrag the year's figures would give for TargetYear.
type FreibetragProjection struct {
	Variant    string // current: the running year from last year's figures; next: next year from this year's
	BaseYear   int
	TargetYear int
	OpensOn    time.Time // 1 November of the year before (§39a Abs. 2 Satz 2)
	Deadline   time.Time // 30 November of TargetYear
	Months     int       // months the Freibetrag is spread over when applied today
	SA         decimal.Decimal
	AGB        decimal.Decimal
	Credit35a4 decimal.Decimal
	Joint      decimal.Decimal // Nr. 2–5 together
	TestSum    decimal.Decimal // what the 600 € Antragsgrenze counts
	Limit      decimal.Decimal
	Eligible   bool
	Total      decimal.Decimal
	Persons    []FreibetragPerson
}

// FreibetragProjection projects the §39a Freibetrag from this year's figures: for the running year
// while it may still be applied for (base = last year), and for next year from 1 November on.
func (c *RuleContext) FreibetragProjection() (FreibetragProjection, bool) {
	sp, ok := SmallParamsFor(c.Year.Year)
	if !ok || len(c.Input.Persons) == 0 {
		return FreibetragProjection{}, false
	}
	today := c.Today
	ty := today.Year()
	nov := func(y, d int) time.Time { return time.Date(y, time.November, d, 0, 0, 0, 0, time.UTC) }
	day := time.Date(ty, today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	fp := FreibetragProjection{BaseYear: c.Year.Year, Limit: sp.LStErmLimit.Value}
	switch {
	case c.Year.Year == ty-1 && !day.After(nov(ty, 30)):
		// §39a Abs. 2 Satz 6/7: spread over the months after the application, but one applied for in
		// January counts from 1 January.
		fp.Variant, fp.TargetYear, fp.Months = "current", ty, 12-int(today.Month())
		if today.Month() == time.January {
			fp.Months = 12
		}
	case c.Year.Year == ty && !day.Before(nov(ty, 1)):
		fp.Variant, fp.TargetYear, fp.Months = "next", ty+1, 12
	default:
		return FreibetragProjection{}, false
	}
	if fp.Months < 1 {
		fp.Months = 1
	}
	fp.OpensOn, fp.Deadline = nov(fp.TargetYear-1, 1), nov(fp.TargetYear, 30)
	v := c.Result.Chosen(c.Choice())
	n := decimal.NewFromInt(int64(len(c.Input.Persons)))
	var kist, donations, unterhalt, vorsBasis decimal.Decimal
	donations = c.Input.Donations
	unterhalt = c.Input.Unterhalt
	for i, pi := range c.Input.Persons {
		kist = kist.Add(pi.KiStPaid)
		donations = donations.Add(pi.Donations)
		unterhalt = unterhalt.Add(pi.Unterhalt)
		vorsBasis = vorsBasis.Add(c.Result.Persons[i].VorsBasis)
	}
	saGross := kist.Add(donations)
	fp.SA = decimal.Max(decimal.Zero, saGross.Sub(sp.LStErmSAPausch.Value.Mul(n)))
	fp.AGB = v.AGB.Krankheit.Add(v.AGB.Pflege).Add(unterhalt)
	fp.Credit35a4 = v.Credit35a.Mul(sp.LStErm35aFactor.Value)
	fp.Joint = fp.SA.Add(fp.AGB).Add(fp.Credit35a4).Round(2)
	// §39a Abs. 3 Satz 3: halved between the spouses only when each has Lohnsteuerabzugsmerkmale;
	// a spouse without wages has none, so the earner takes all of Nr. 2–5.
	earners := 0
	for _, pi := range c.Input.Persons {
		if pi.Gross.IsPositive() {
			earners++
		}
	}
	shareOf := func(gross decimal.Decimal) decimal.Decimal {
		switch {
		case earners == 1 && gross.IsPositive():
			return fp.Joint
		case earners == 1:
			return decimal.Zero
		}
		return fp.Joint.Div(n).Round(2)
	}
	// §39a Abs. 2 Satz 4: Werbungskosten above the Pauschbetrag, Basis-Vorsorge (§10 Abs. 1 Nr. 3
	// Satz 1), Sonderausgaben, Krankheitskosten (§33, before the zumutbare Belastung) and the
	// deductible §33a / §33b Abs. 6 amounts, for spouses together (Abs. 3).
	fp.TestSum = saGross.Add(vorsBasis).Add(v.AGB.Costs).Add(v.AGB.Pflege).Add(unterhalt)
	for i, pi := range c.Input.Persons {
		r := c.Result.Persons[i]
		var wk decimal.Decimal
		if pi.Gross.IsPositive() {
			wk = decimal.Max(decimal.Zero, r.WKActual.Sub(c.Params.ArbeitnehmerPauschbetrag.Value))
			if c.Params.UnionFeesOnTop {
				wk = wk.Add(pi.UnionFees)
			}
		}
		wk = wk.Round(2)
		fp.TestSum = fp.TestSum.Add(wk)
		name := ""
		if p, ok := c.Person(pi.UserID); ok {
			name = p.DisplayName
		}
		share := shareOf(pi.Gross)
		fpp := FreibetragPerson{PersonID: pi.UserID, Person: name, WKOver: wk, Share: share, Total: wk.Add(share)}
		months := decimal.NewFromInt(int64(fp.Months))
		fpp.Monthly = fpp.Total.Div(months).Round(2)
		rate := v.MarginalRate
		for _, pt := range v.PerPerson {
			if pt.UserID == pi.UserID && pt.MarginalRate.IsPositive() {
				rate = pt.MarginalRate
			}
		}
		fpp.NetMonthly = fpp.Total.Mul(rate).Div(months).Round(2)
		fp.Total = fp.Total.Add(fpp.Total)
		fp.Persons = append(fp.Persons, fpp)
	}
	fp.TestSum = fp.TestSum.Round(2)
	fp.Eligible = fp.TestSum.GreaterThan(fp.Limit)
	return fp, true
}

func ruleFreibetrag39a(c *RuleContext) []Draft {
	fp, ok := c.FreibetragProjection()
	if !ok || !fp.Total.GreaterThanOrEqual(decimal.NewFromInt(100)) {
		return nil
	}
	variant, sev := fp.Variant, SevHint
	if !fp.Eligible {
		variant, sev = "below_limit", SevInfo
	}
	var parts []string
	var net decimal.Decimal
	for _, p := range fp.Persons {
		if p.Total.IsPositive() {
			parts = append(parts, p.Person+": "+wholeEUR(p.Total))
		}
		net = net.Add(p.NetMonthly)
	}
	return []Draft{{Key: strconv.Itoa(fp.TargetYear), Variant: variant, Severity: sev, Form: FormN, Deadline: ptr(fp.Deadline),
		Private: !c.shared,
		Params: map[string]string{"target": strconv.Itoa(fp.TargetYear), "base": strconv.Itoa(fp.BaseYear),
			"amount_eur": eurs(fp.Total), "split": strings.Join(parts, ", "), "months": strconv.Itoa(fp.Months),
			"net_eur": eurs(net), "test_eur": eurs(fp.TestSum), "limit_eur": eurs(fp.Limit),
			"deadline": date(fp.Deadline), "date": date(fp.OpensOn)},
		Cites: []Citation{lawCite(srcEStG39aA1), lawCite(srcEStG39aA2), lawCite(srcEStG39aA3), lawCite(srcEStG46Nr4)}}}
}

// --- R112: Freistellungsauftrag split ---

// FSARow is one domestic bank or broker in the proposal.
type FSARow struct {
	Broker     string
	Persons    []uuid.UUID
	Income     decimal.Decimal // positive capital income of the year there
	Used       decimal.Decimal // Sparer-Pauschbetrag the bank applied
	Withheld   decimal.Decimal // KapESt + Soli + KiSt withheld there
	Proposed   decimal.Decimal
	Visibility scope.Visibility
}

// FSAProposal splits the Sparer-Pauschbetrag across the domestic banks by this year's income.
type FSAProposal struct {
	Limit   decimal.Decimal
	Joint   bool // spouses: one joint order per bank covers both (2,000 €)
	Rows    []FSARow
	Foreign decimal.Decimal // income at foreign brokers (no Freistellungsauftrag possible)
	Used    decimal.Decimal
	// NeedsChange: a bank withheld tax although the proposal gives it more than it used.
	NeedsChange bool
}

func roundUp10(d decimal.Decimal) decimal.Decimal {
	return d.Div(decimal.NewFromInt(10)).Ceil().Mul(decimal.NewFromInt(10))
}

// FSAProposal is the year's proposal (ok false without domestic income data).
func (c *RuleContext) FSAProposal() (FSAProposal, bool) {
	if len(c.Persons) == 0 {
		return FSAProposal{}, false
	}
	fp := FSAProposal{Limit: c.Params.SparerPauschbetrag.Value.Mul(decimal.NewFromInt(int64(len(c.Persons)))),
		Joint: c.couple()}
	idx := map[string]int{}
	for _, b := range c.Facts.Capital {
		if b.Foreign {
			fp.Foreign = fp.Foreign.Add(decimal.Max(decimal.Zero, b.Income.Add(b.FundTaxable)))
			continue
		}
		key := strings.ToLower(strings.TrimSpace(b.Broker))
		if !fp.Joint {
			key = b.UserID.String() + "|" + key
		}
		i, ok := idx[key]
		if !ok {
			i = len(fp.Rows)
			idx[key] = i
			fp.Rows = append(fp.Rows, FSARow{Broker: b.Broker, Visibility: scope.Household})
		}
		r := &fp.Rows[i]
		if !slices.Contains(r.Persons, b.UserID) {
			r.Persons = append(r.Persons, b.UserID)
		}
		r.Income = r.Income.Add(b.Income.Add(b.FundTaxable))
		r.Used = r.Used.Add(b.AllowanceUsed)
		r.Withheld = r.Withheld.Add(b.KapESt).Add(b.Soli).Add(b.KiSt)
		if b.Visibility != scope.Household {
			r.Visibility = scope.Private
		}
	}
	if len(fp.Rows) == 0 {
		return FSAProposal{}, false
	}
	for i := range fp.Rows {
		fp.Rows[i].Income = decimal.Max(decimal.Zero, fp.Rows[i].Income).Round(2)
		fp.Used = fp.Used.Add(fp.Rows[i].Used)
	}
	slices.SortStableFunc(fp.Rows, func(a, b FSARow) int {
		if c := b.Income.Cmp(a.Income); c != 0 {
			return c
		}
		return cmp.Compare(strings.ToLower(a.Broker), strings.ToLower(b.Broker))
	})
	left := fp.Limit
	for i := range fp.Rows {
		give := decimal.Min(roundUp10(fp.Rows[i].Income), left)
		fp.Rows[i].Proposed, left = give, left.Sub(give)
	}
	// What no income asks for stays with the bank of the most income (a rate rise lands there first).
	if left.IsPositive() && fp.Rows[0].Income.IsPositive() {
		fp.Rows[0].Proposed = fp.Rows[0].Proposed.Add(left)
	}
	for _, r := range fp.Rows {
		if r.Withheld.IsPositive() && r.Proposed.GreaterThan(r.Used.Add(decimal.NewFromInt(1))) {
			fp.NeedsChange = true
		}
	}
	return fp, true
}

func ruleFSASplit(c *RuleContext) []Draft {
	fp, ok := c.FSAProposal()
	if !ok {
		return nil
	}
	var parts []string
	var vis []scope.Visibility
	for _, r := range fp.Rows {
		vis = append(vis, r.Visibility)
		if r.Proposed.IsPositive() {
			parts = append(parts, r.Broker+" "+wholeEUR(r.Proposed))
		}
	}
	if len(parts) == 0 {
		return nil
	}
	variant, sev := "reallocate", SevHint
	if !fp.NeedsChange {
		// The yearly look ahead: in the last quarter of the running year.
		if c.Today.Year() != c.Year.Year || c.Today.Month() < time.October {
			return nil
		}
		variant, sev = "plan", SevInfo
	}
	kind := "einzeln"
	if fp.Joint {
		kind = "gemeinsam"
	}
	return []Draft{{Key: "fsa", Variant: variant, Severity: sev, Form: FormKAP, Private: private(vis...),
		Params: map[string]string{"split": strings.Join(parts, ", "), "limit_eur": eurs(fp.Limit), "used_eur": eurs(fp.Used),
			"kind": kind, "next": strconv.Itoa(c.Year.Year + 1)},
		Cites: []Citation{lawCite(srcEStG20Abs9), lawCite(srcEStG44a), paramCite("Sparer-Pauschbetrag", c.Params.SparerPauschbetrag)}}}
}

// --- R113: Kirchensteuer and the denomination ---

// KiSt check statuses.
const (
	KiStWithheldNoChurch = "withheld"     // KiSt withheld while no denomination is set
	KiStNotWithheld      = "not_withheld" // a denomination is set but the payroll withholds none
)

// KiStCheck is one person's church-tax check.
type KiStCheck struct {
	PersonID   uuid.UUID
	Person     string
	Church     Church
	ChurchSet  bool // the person's settings are stored (else the default «none»)
	Wage       decimal.Decimal
	Capital    decimal.Decimal
	Lohnsteuer decimal.Decimal
	Status     string
	Visibility scope.Visibility
}

// KiStChecks lists the persons whose church tax does not fit their denomination.
func (c *RuleContext) KiStChecks() []KiStCheck {
	var out []KiStCheck
	for _, p := range c.Persons {
		ch := KiStCheck{PersonID: p.UserID, Person: p.DisplayName, Church: p.Church, ChurchSet: p.ID != uuid.Nil,
			Visibility: scope.Household}
		for _, w := range c.Facts.Wages {
			if w.UserID == p.UserID {
				ch.Wage, ch.Lohnsteuer = ch.Wage.Add(w.KiSt), ch.Lohnsteuer.Add(w.Lohnsteuer)
				if w.Visibility != scope.Household {
					ch.Visibility = scope.Private
				}
			}
		}
		for _, b := range c.Facts.Capital {
			if b.UserID == p.UserID && b.KiSt.IsPositive() {
				ch.Capital = ch.Capital.Add(b.KiSt)
				if b.Visibility != scope.Household {
					ch.Visibility = scope.Private
				}
			}
		}
		none := p.Church == ChurchNone || p.Church == ""
		switch {
		case none && (ch.Wage.IsPositive() || ch.Capital.IsPositive()):
			ch.Status = KiStWithheldNoChurch
		case !none && ch.Lohnsteuer.GreaterThan(decimal.NewFromInt(100)) && ch.Wage.IsZero():
			ch.Status = KiStNotWithheld
		default:
			continue
		}
		out = append(out, ch)
	}
	return out
}

func ruleChurchTax(c *RuleContext) []Draft {
	var out []Draft
	for _, ch := range c.KiStChecks() {
		params := map[string]string{"person": ch.Person, "wage_eur": eurs(ch.Wage), "capital_eur": eurs(ch.Capital),
			"church": string(ch.Church)}
		cites := []Citation{lawCite(srcEStG39e), lawCite(srcEStG51a)}
		base := Draft{Person: uid(ch.PersonID), Private: private(ch.Visibility), Params: params, Cites: cites}
		switch ch.Status {
		case KiStWithheldNoChurch:
			if ch.Wage.IsPositive() {
				d := base
				d.Key, d.Variant, d.Severity, d.Form = ch.PersonID.String()+"|wage", "wage", SevWarn, FormN
				out = append(out, d)
			}
			if ch.Capital.IsPositive() {
				d := base
				d.Key, d.Variant, d.Severity, d.Form = ch.PersonID.String()+"|capital", "capital", SevWarn, FormKAP
				out = append(out, d)
			}
		case KiStNotWithheld:
			d := base
			d.Key, d.Variant, d.Severity, d.Form = ch.PersonID.String()+"|not_withheld", "not_withheld", SevInfo, FormN
			out = append(out, d)
		}
	}
	return out
}
