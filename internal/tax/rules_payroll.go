package tax

import (
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Payroll plausibility (§9.78): R131 the social insurance contributions summed from payslips
// against the Beitragsbemessungsgrenzen, R132 the months a certificate or the employment spans that
// no payslip shows. Both read the per-month payslip view payroll hands over (WageSummary.SlipMonths).

func payrollRules() []Rule {
	return []Rule{
		{"R131", ruleSVPlausibility},
		{"R132", rulePayrollGap},
	}
}

// R132's certificate variant cites the electronic transmission of the LStB (§41b Abs. 1 EStG) and
// the prefilled return (§150 Abs. 7 Satz 2 AO: third-party data counts as the taxpayer's unless
// they state otherwise): a certificate without payslips never blocks the return.
var (
	srcEStG41b   = Source{"§41b Abs. 1 EStG (elektronische Lohnsteuerbescheinigung)", "https://www.gesetze-im-internet.de/estg/__41b.html", true}
	srcAO150Abs7 = Source{"§150 Abs. 7 Satz 2 AO (übermittelte Daten gelten als Angaben des Steuerpflichtigen)", "https://www.gesetze-im-internet.de/ao_1977/__150.html", true}
)

// payrollRuleVariants lists every variant the rules above produce (TestTextsComplete).
var payrollRuleVariants = map[string][]string{
	"R131": {"missing", "low"},
	"R132": {"certificate", "months"},
}

// svField is one contribution R131 found too low for one employment's payslip months.
type svField struct {
	Key      string          // kv, pv, rv, av
	Actual   decimal.Decimal // summed from the payslips
	Min      decimal.Decimal // the lowest contribution the wage and the BBG allow
	Expected decimal.Decimal // at the usual rate
	Missing  []int           // payslip months that do not print it
}

// svGap is one employment whose payslip months hold too little social insurance.
type svGap struct {
	Wage   WageSummary
	Months []int
	Gross  decimal.Decimal
	Fields []svField
}

// basisAffected reports whether the gap understates the KV/PV Basis (§10 Abs. 1 Nr. 3 EStG).
func (g svGap) basisAffected() bool {
	return slices.ContainsFunc(g.Fields, func(f svField) bool { return f.Key == "kv" || f.Key == "pv" })
}

// svSelfInsured are the persons whose KV/PV is not withheld by payroll: a PKV basic tariff or a
// voluntary GKV paid to the Kasse directly in the insurance register.
func (c *RuleContext) svSelfInsured() map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, v := range c.Facts.Insurances {
		if v.Status == InsuranceDismissed || (v.Type != InsPKVBasis && v.Type != InsGKVVoluntary) {
			continue
		}
		p := v.OwnerID
		if v.PolicyholderUserID != nil {
			p = *v.PolicyholderUserID
		}
		out[p] = true
	}
	return out
}

// svBase is the contribution base of the summed payslip months under a Beitragsbemessungsgrenze:
// the laufendes Entgelt capped at the monthly limit (BBG / 12, §223 Abs. 3 SGB V, §157 SGB VI),
// unused headroom not carried on; an Einmalbezug (bonus, RSU vest) is liable up to the anteilige
// Jahres-BBG of the months so far less what is already liable (§23a Abs. 3 SGB IV). A month whose
// sonstige Bezüge are unknown counts as laufend, so the base is a lower bound. The months passed
// have a positive wage (a month without one has no SV-Tage).
func svBase(ms []SlipMonth, bbg decimal.Decimal) decimal.Decimal {
	monthly := bbg.Div(decimal.NewFromInt(12))
	cum := decimal.Zero
	for k, m := range ms {
		once := decimal.Min(decimal.Max(m.OneOff, decimal.Zero), decimal.Max(m.Gross, decimal.Zero))
		cum = cum.Add(decimal.Min(m.Gross.Sub(once), monthly))
		room := monthly.Mul(decimal.NewFromInt(int64(k + 1))).Sub(cum)
		cum = cum.Add(decimal.Min(once, decimal.Max(room, decimal.Zero)))
	}
	return cum
}

// SVGaps are the employments whose payslip months (the ones summed because no certificate covers
// them) hold far less social insurance than a wage above the Beitragsbemessungsgrenze implies.
func (c *RuleContext) SVGaps() []svGap {
	bp, ok := BescheidParamsFor(c.Year.Year)
	pp, ok2 := PayrollParamsFor(c.Year.Year)
	if !ok || !ok2 {
		return nil
	}
	self := c.svSelfInsured()
	var out []svGap
	for _, w := range c.Facts.Wages {
		var ms []SlipMonth
		for _, m := range w.SlipMonths {
			if m.Summed && m.Gross.IsPositive() {
				ms = append(ms, m)
			}
		}
		if len(ms) == 0 {
			continue
		}
		slices.SortFunc(ms, func(a, b SlipMonth) int { return a.Month - b.Month })
		g := svGap{Wage: w}
		sums := map[string]decimal.Decimal{}
		for _, m := range ms {
			g.Months = append(g.Months, m.Month)
			g.Gross = g.Gross.Add(m.Gross)
			sums["kv"], sums["pv"] = sums["kv"].Add(m.KV), sums["pv"].Add(m.PV)
			sums["rv"], sums["av"] = sums["rv"].Add(m.RV), sums["av"].Add(m.AV)
		}
		share := decimal.NewFromInt(int64(len(ms))).Div(decimal.NewFromInt(12))
		half := decimal.NewFromFloat(0.5)
		for _, f := range []struct {
			key           string
			minRate, rate decimal.Decimal
			bbg           decimal.Decimal
		}{
			{"kv", pp.KVRate.Value, pp.KVRate.Value.Add(pp.KVZusatzAvg.Value.Mul(half)), bp.BBGKV.Value},
			{"pv", pp.PVRateMin.Value, pp.PVRate.Value, bp.BBGKV.Value},
			{"rv", pp.RVRate.Value, pp.RVRate.Value, bp.BBGRV.Value},
			{"av", pp.AVRate.Value, pp.AVRate.Value, bp.BBGRV.Value},
		} {
			if g.Gross.LessThan(f.bbg.Mul(share).Mul(pp.SVAboveBBG.Value)) {
				continue // not well above the limit: the wage alone does not say what is due
			}
			if (f.key == "kv" || f.key == "pv") && self[w.UserID] {
				continue // PKV or a voluntary GKV paid directly: payroll withholds no KV/PV
			}
			if f.key == "rv" && sums["rv"].IsZero() && sums["av"].IsPositive() {
				continue // exempt from RV (berufsständische Versorgung, §6 SGB VI) while AV is withheld
			}
			base := svBase(ms, f.bbg)
			fd := svField{Key: f.key, Actual: sums[f.key].Round(2), Min: base.Mul(f.minRate).Round(2), Expected: base.Mul(f.rate).Round(2)}
			// A month above the monthly limit that prints no contribution is a payslip read without
			// its SV block, a reading gap on its own: the contribution is due on every month's wage
			// (§§ 220, 223 SGB V; §§ 157, 162 SGB VI; § 341 SGB III; § 54 SGB XI), and the sum check
			// alone let a third of the months go missing (more when another month's Gesamtbeitrag
			// was read as the employee's share). A short month below the limit says nothing on its
			// own; it is listed only when the sum is short as well.
			short := fd.Actual.LessThan(fd.Min.Mul(pp.SVShortfall.Value))
			monthlyLimit := f.bbg.Div(decimal.NewFromInt(12)).Mul(pp.SVAboveBBG.Value)
			for _, m := range ms {
				if slices.Contains(m.Unprinted, f.key) && (short || !m.Gross.LessThan(monthlyLimit)) {
					fd.Missing = append(fd.Missing, m.Month)
				}
			}
			if len(fd.Missing) == 0 && !short {
				continue
			}
			g.Fields = append(g.Fields, fd)
		}
		if len(g.Fields) > 0 {
			out = append(out, g)
		}
	}
	return out
}

var svLabels = map[string]string{"kv": "KV", "pv": "PV", "rv": "RV", "av": "AV"}

// --- R131: social insurance on the payslips against the BBG ---

func ruleSVPlausibility(c *RuleContext) []Draft {
	bp, _ := BescheidParamsFor(c.Year.Year)
	pp, _ := PayrollParamsFor(c.Year.Year)
	var out []Draft
	for _, g := range c.SVGaps() {
		w := g.Wage
		var names, missing, amounts []string
		actual, minimum, expected := decimal.Zero, decimal.Zero, decimal.Zero
		variant := "low"
		for _, f := range g.Fields {
			names = append(names, svLabels[f.Key])
			if len(f.Missing) > 0 {
				variant = "missing"
				missing = append(missing, svLabels[f.Key]+": "+monthList(f.Missing))
			}
			amounts = append(amounts, svLabels[f.Key]+" "+wholeEUR(f.Actual)+" / ≥ "+wholeEUR(f.Min))
			actual, minimum, expected = actual.Add(f.Actual), minimum.Add(f.Min), expected.Add(f.Expected)
		}
		var affected []string
		if g.basisAffected() {
			affected = append(affected, "R036", "R037")
		}
		if slices.ContainsFunc(g.Fields, func(f svField) bool { return f.Key == "rv" }) {
			affected = append(affected, "R030", "R130") // the GRV the Basisrente room is measured against
		}
		effects := "—"
		if len(affected) > 0 {
			effects = strings.Join(affected, ", ")
		}
		params := map[string]string{"employer": employerName(w.Employer), "fields": strings.Join(names, ", "),
			"missing": strings.Join(missing, "; "), "amounts": strings.Join(amounts, "; "), "months": monthList(g.Months),
			"n": strconv.Itoa(len(g.Months)), "gross_eur": money(g.Gross), "actual_eur": money(actual),
			"min_eur": money(minimum), "expected_eur": money(expected), "affected": effects}
		if p, ok := c.Person(w.UserID); ok {
			params["person"] = p.DisplayName
		}
		out = append(out, Draft{Key: w.UserID.String() + "|" + strings.ToLower(w.Employer), Variant: variant, Severity: SevWarn,
			Form: FormVorsorge, Person: uid(w.UserID), Params: params, Private: private(w.Visibility),
			Cites: []Citation{lawCite(srcEStG10Abs4), paramCite("BBG KV", bp.BBGKV), paramCite("BBG RV", bp.BBGRV),
				paramCite("KV Arbeitnehmeranteil", pp.KVRate), paramCite("PV Arbeitnehmeranteil", pp.PVRate),
				paramCite("RV Arbeitnehmeranteil", pp.RVRate), paramCite("AV Arbeitnehmeranteil", pp.AVRate)}})
	}
	return out
}

// --- R132: payroll months without a payslip ---

func rulePayrollGap(c *RuleContext) []Draft {
	withSlips := map[uuid.UUID]bool{}
	for _, w := range c.Facts.Wages {
		if len(w.SlipMonths) > 0 {
			withSlips[w.UserID] = true
		}
	}
	var out []Draft
	for _, w := range c.Facts.Wages {
		has, covered := map[int]bool{}, map[int]bool{}
		slipLSt := map[int]decimal.Decimal{}
		for _, m := range w.SlipMonths {
			has[m.Month] = true
			slipLSt[m.Month] = slipLSt[m.Month].Add(m.Lohnsteuer)
		}
		for _, s := range w.CertificateSpans {
			for m := max(s.From, 1); m <= min(s.To, 12); m++ {
				covered[m] = true
			}
		}
		key := w.UserID.String() + "|" + strings.ToLower(w.Employer)
		params := func(kv ...string) map[string]string {
			m := map[string]string{"employer": employerName(w.Employer)}
			if p, ok := c.Person(w.UserID); ok {
				m["person"] = p.DisplayName
			}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return m
		}
		// A certificate whose months the person's payslips do not show: its Lohnsteuer cannot be
		// checked against them. Only for a person who keeps payslips at all.
		if withSlips[w.UserID] {
			var months []int
			var spans []MonthSpan
			lst, fromSlips := decimal.Zero, decimal.Zero
			for _, s := range w.CertificateSpans {
				var miss []int
				shown := decimal.Zero
				for m := max(s.From, 1); m <= min(s.To, 12); m++ {
					if has[m] {
						shown = shown.Add(slipLSt[m])
					} else {
						miss = append(miss, m)
					}
				}
				if len(miss) == 0 {
					continue
				}
				months, spans = append(months, miss...), append(spans, s)
				lst, fromSlips = lst.Add(s.Lohnsteuer), fromSlips.Add(shown)
			}
			// A hint, not a warning: the certificate counts (the employer transmitted it, ELSTER's
			// prefill carries it); the payslips are only the cross-check of its Lohnsteuer.
			if len(months) > 0 {
				slips := make([]string, len(months))
				for i, m := range months {
					slips[i] = monthOfYear(m, c.Year.Year)
				}
				out = append(out, Draft{Key: key + ":certificate", Variant: "certificate", Severity: SevHint, Form: FormN,
					Person: uid(w.UserID), Private: private(w.Visibility),
					Params: params("months", monthList(months), "n", strconv.Itoa(len(months)),
						"cert_months", spanList(spans, c.Year.Year), "lst_eur", money(lst), "slips_lst_eur", money(fromSlips),
						"open_eur", money(lst.Sub(fromSlips)), "slip_months", strings.Join(slips, ", "),
						"year", strconv.Itoa(c.Year.Year)),
					Cites: []Citation{lawCite(srcEStG41b), lawCite(srcAO150Abs7)}})
			}
		}
		// Months between the first and the last month of the employment that neither a payslip nor
		// a certificate shows: their wage and Lohnsteuer are counted nowhere.
		first, last := 13, 0
		for m := 1; m <= 12; m++ {
			if has[m] || covered[m] {
				first, last = min(first, m), max(last, m)
			}
		}
		var gaps []int
		for m := first + 1; m < last; m++ {
			if !has[m] && !covered[m] {
				gaps = append(gaps, m)
			}
		}
		if len(gaps) > 0 {
			out = append(out, Draft{Key: key + ":months", Variant: "months", Severity: SevWarn, Form: FormN,
				Person: uid(w.UserID), Private: private(w.Visibility),
				Params: params("months", monthList(gaps), "n", strconv.Itoa(len(gaps)),
					"first", monthOfYear(first, c.Year.Year), "last", monthOfYear(last, c.Year.Year))})
		}
	}
	return out
}
