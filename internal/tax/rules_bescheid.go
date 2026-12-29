package tax

import (
	"maps"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Rules of the Steuerbescheid check and the simulator (ARCHITECTURE.md §9.37), R095–R099:
//
//	R095  Bescheid ↔ Erklärung: each root figure that differs, and the Festsetzung in total (T30)
//	R096  Verfahren: Einspruchsfrist (§122 Abs. 2 Nr. 1, §355 Abs. 1 AO), Vorläufigkeitsvermerk
//	      (§165 AO), Vorbehalt der Nachprüfung (§164 AO)
//	R097  Erstattung / Nachzahlung against the bank (§36 Abs. 4 EStG, §226, §240 AO)
//	R098  Vorauszahlungen against the bank and the Herabsetzungsantrag (§37 EStG, T29)
//	R099  Steuerklassen: the current combination's expected settlement against the others (T27)
//
// A finding built from a private notice, a private payment row or a calculation that uses private
// data is private to the viewer (Draft.Private); a household notice the spouse owns is compared in
// the viewer's own scope with the viewer's own view of the year.

func bescheidRules() []Rule {
	return []Rule{
		{"R095", ruleBescheidCompare},
		{"R096", ruleBescheidProcedure},
		{"R097", ruleBescheidSettlement},
		{"R098", ruleBescheidPrepayments},
		{"R099", ruleSteuerklassenSim},
	}
}

// bescheidRuleVariants lists every variant the rules above produce (TestTextsComplete).
var bescheidRuleVariants = map[string][]string{
	"R095": {"row_worse", "row_better", "tax_higher", "tax_lower", "matches", "deviation_note"},
	"R096": {"appeal_running", "appeal_action", "provisional", "review_reserve"},
	"R097": {"refund_received", "refund_differs", "refund_missing", "backpay_due", "backpay_paid", "backpay_differs", "backpay_missing"},
	"R098": {"prepay_missing", "prepay_differs", "prepay_ok", "reduce", "increase"},
	"R099": {"backpay", "refund_large"},
}

func init() { maps.Copy(findingTexts, bescheidTexts) }

// assessments are the current visible assessments of the context's year: the newest per case, an
// Änderungsbescheid replacing the notice it changes and copies of one notice folded (bescheid_supersede.go).
func (c *RuleContext) assessments() []TaxNotice {
	return currentAssessments(c.Notices, c.Year.Year, c.Viewer)
}

func noticeCites(n TaxNotice, extra ...Source) []Citation {
	label := "Steuerbescheid"
	if n.Kind == NoticePrepayment {
		label = "Vorauszahlungsbescheid"
	}
	if n.IssuedOn != nil {
		label += " " + n.IssuedOn.Format("02.01.2006")
	}
	cites := []Citation{evidenceCite("document", n.DocumentID, label)}
	for _, s := range extra {
		cites = append(cites, lawCite(s))
	}
	return cites
}

// appealOpen reports the Einspruch deadline while it runs.
func (c *RuleContext) appealOpen(n TaxNotice) (*time.Time, bool) {
	if n.AppealUntil == nil {
		return nil, false
	}
	today := time.Date(c.Today.Year(), c.Today.Month(), c.Today.Day(), 0, 0, 0, 0, time.UTC)
	if today.After(*n.AppealUntil) {
		return nil, false
	}
	return n.AppealUntil, true
}

func rowForm(key string) Form {
	switch key {
	case FigBrutto, FigWerbungskosten, FigSteuerabzugLohn:
		return FormN
	case FigVorsorge:
		return FormVorsorge
	case FigCredit35a:
		return FormHaushaltsnah
	}
	return FormMain
}

// --- R095: Bescheid ↔ Erklärung ---

func ruleBescheidCompare(c *RuleContext) []Draft {
	var out []Draft
	for _, n := range c.assessments() {
		cmp := CompareNotice(n, c)
		priv := n.Visibility != scope.Household || !c.shared
		due, open := c.appealOpen(n)
		base := map[string]string{"date": "", "deadline": ""}
		if n.IssuedOn != nil {
			base["date"] = date(*n.IssuedOn)
		}
		if open {
			base["deadline"] = date(*due)
		}
		params := func(kv ...string) map[string]string {
			m := maps.Clone(base)
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i]] = kv[i+1]
			}
			return m
		}
		key := "notice:" + n.ID.String()
		var worse bool
		for _, r := range cmp.Rows {
			d := Draft{Key: key + ":" + r.Key, Form: rowForm(r.Key), Private: priv,
				Cites: noticeCites(n, srcAO355, srcAO122),
				Params: params("field", FigureLabel(r.Key), "ours_eur", money(r.Ours), "theirs_eur", money(r.Theirs),
					"diff_eur", money(r.Diff().Abs()))}
			if r.Person != nil {
				d.Key += ":" + r.Person.String()
				d.Person = r.Person
				if p, ok := c.Person(*r.Person); ok {
					d.Params["field"] += " (" + p.DisplayName + ")"
				}
			}
			if r.Unfavourable {
				worse = true
				d.Variant, d.Severity = "row_worse", SevWarn
				// With the Festsetzung printed, tax_higher carries the whole difference; the row's
				// own estimate would count the same euros twice in the overview.
				if !cmp.HasTax {
					d.Effect = positive(r.Effect)
				}
				if open {
					d.Severity, d.Deadline = SevAction, due
				}
			} else {
				d.Variant, d.Severity = "row_better", SevInfo
			}
			out = append(out, d)
		}
		if cmp.HasTax {
			diff := cmp.TaxDiff()
			d := Draft{Key: key + ":tax", Form: FormMain, Private: priv, Cites: noticeCites(n, srcAO355, srcAO122),
				Params: params("ours_eur", money(cmp.OursTax), "theirs_eur", money(cmp.TheirsTax), "diff_eur", money(diff.Abs()))}
			switch {
			case diff.GreaterThan(taxTolerance):
				worse = true
				d.Variant, d.Severity, d.Effect = "tax_higher", SevWarn, positive(diff.Round(0))
				if open {
					d.Severity, d.Deadline = SevAction, due
				}
			case diff.LessThan(taxTolerance.Neg()):
				d.Variant, d.Severity = "tax_lower", SevInfo
			default:
				d.Variant, d.Severity = "matches", SevInfo
			}
			out = append(out, d)
		}
		if n.Deviation && !worse {
			d := Draft{Key: key + ":deviation", Variant: "deviation_note", Severity: SevWarn, Form: FormMain, Private: priv,
				Cites: noticeCites(n, srcAO355), Params: params("text", n.DeviationText)}
			if open {
				d.Deadline = due
			}
			out = append(out, d)
		}
	}
	return out
}

// --- R096: Einspruchsfrist, Vorläufigkeit, Vorbehalt der Nachprüfung ---

func ruleBescheidProcedure(c *RuleContext) []Draft {
	var out []Draft
	for _, n := range c.assessments() {
		priv := n.Visibility != scope.Household
		key := "notice:" + n.ID.String()
		if due, open := c.appealOpen(n); open && n.Bekanntgabe != nil {
			cmp := CompareNotice(n, c)
			d := Draft{Key: key + ":appeal", Variant: "appeal_running", Severity: SevInfo, Form: FormMain, Private: priv || !c.shared,
				Deadline: due, Cites: noticeCites(n, srcAO122, srcAO355),
				Params: map[string]string{"deadline": date(*due), "date": date(*n.Bekanntgabe)}}
			if len(cmp.Unfavourable()) > 0 || cmp.TaxDiff().GreaterThan(taxTolerance) || n.Deviation {
				d.Variant, d.Severity = "appeal_action", SevAction
			}
			out = append(out, d)
		}
		if n.Provisional {
			out = append(out, Draft{Key: key + ":provisional", Variant: "provisional", Severity: SevInfo, Form: FormMain,
				Private: priv, Cites: noticeCites(n, srcAO165), Params: map[string]string{"text": n.Provisions}})
		}
		if n.ReviewReserve {
			out = append(out, Draft{Key: key + ":review", Variant: "review_reserve", Severity: SevInfo, Form: FormMain,
				Private: priv, Cites: noticeCites(n, srcAO164)})
		}
	}
	return out
}

// --- R097: Erstattung / Nachzahlung against the bank ---

func ruleBescheidSettlement(c *RuleContext) []Draft {
	bp, _ := BescheidParamsFor(c.Year.Year)
	var out []Draft
	// Every Abrechnung counts (an original's and an Änderungsbescheid's); copies count once.
	for _, n := range distinctAssessments(c.Notices, c.Year.Year, c.Viewer) {
		for _, p := range n.Payments {
			if p.Kind != PaySettlement {
				continue
			}
			priv := p.Visibility != scope.Household || n.Visibility != scope.Household
			d := Draft{Key: "notice:" + n.ID.String() + ":settlement", Form: FormMain, Private: priv,
				Cites:  noticeCites(n, srcEStG36Abs4),
				Params: map[string]string{"amount_eur": money(p.Expected.Abs()), "date": date(p.Due)}}
			if p.TransactionID != nil {
				d.Cites = append(d.Cites, evidenceCite("transaction", *p.TransactionID, "Buchung "+p.PaidOn.Format("02.01.2006")))
				d.Params["paid_eur"] = money(p.Paid.Abs())
				d.Params["date"] = date(*p.PaidOn)
			}
			refund := p.Expected.IsPositive()
			switch {
			case refund && p.Status == PayMatched:
				d.Variant, d.Severity = "refund_received", SevInfo
			// A refund not (fully) received is money due, not a tax saving: no Effect (the overview
			// sums Effects as potential); the amount is in the text.
			case refund && p.Status == PayDiffers:
				d.Variant, d.Severity = "refund_differs", SevWarn
				d.Cites = append(d.Cites, lawCite(srcAO226))
			case refund && p.Status == PayMissing:
				d.Variant, d.Severity = "refund_missing", SevWarn
			case refund:
				continue // pending: the Finanzamt pays within days of the Bekanntgabe
			case p.Status == PayMatched:
				d.Variant, d.Severity = "backpay_paid", SevInfo
			case p.Status == PayDiffers:
				d.Variant, d.Severity = "backpay_differs", SevWarn
			case p.Status == PayMissing:
				d.Variant, d.Severity = "backpay_missing", SevAction
				d.Effect = positive(Saeumniszuschlag(bp, p.Expected, p.Due, c.Today))
				d.Params["date"] = date(p.Due)
				d.Cites = append(d.Cites, lawCite(srcAO240))
			default:
				d.Variant, d.Severity, d.Deadline = "backpay_due", SevAction, ptr(p.Due)
				d.Params["deadline"] = date(p.Due)
			}
			out = append(out, d)
		}
	}
	return out
}

// --- R098: Vorauszahlungen ---

func ruleBescheidPrepayments(c *RuleContext) []Draft {
	bp, ok := BescheidParamsFor(c.Year.Year)
	if !ok {
		return nil
	}
	latest := latestPrepayments(c.Notices)
	var out []Draft
	var prepaid decimal.Decimal
	anyPrivate := !c.shared
	for _, n := range c.Notices {
		var ok, past int
		priv := n.Visibility != scope.Household
		for _, pp := range n.Prepayments {
			if pp.Due.Year() == c.Year.Year && latest[n.DocumentID][pp.Due] {
				prepaid = prepaid.Add(pp.Amount)
				anyPrivate = anyPrivate || priv
			}
		}
		for _, p := range n.Payments {
			if p.Kind != PayPrepayment || prepaymentYear(n, p) != c.Year.Year {
				continue
			}
			ppriv := priv || p.Visibility != scope.Household
			d := Draft{Key: "notice:" + n.ID.String() + ":prepay:" + date(p.Due), Form: FormMain, Private: ppriv,
				Cites:  noticeCites(n, srcEStG37, srcAO240),
				Params: map[string]string{"amount_eur": money(p.Expected.Abs()), "date": date(p.Due)}}
			switch p.Status {
			case PayMatched:
				ok++
				past++
				continue
			case PayDiffers:
				past++
				d.Variant, d.Severity = "prepay_differs", SevWarn
				d.Params["paid_eur"] = money(p.Paid.Abs())
				d.Cites = append(d.Cites, evidenceCite("transaction", *p.TransactionID, "Buchung "+p.PaidOn.Format("02.01.2006")))
			case PayMissing:
				past++
				d.Variant, d.Severity = "prepay_missing", SevAction
				d.Effect = positive(Saeumniszuschlag(bp, p.Expected, p.Due, c.Today))
			default:
				continue
			}
			out = append(out, d)
		}
		if ok > 0 && ok == past {
			out = append(out, Draft{Key: "notice:" + n.ID.String() + ":prepay_ok", Variant: "prepay_ok", Severity: SevInfo,
				Form: FormMain, Private: priv, Cites: noticeCites(n, srcEStG37),
				Params: map[string]string{"n": strconv.Itoa(ok)}})
		}
	}
	if !prepaid.IsPositive() {
		return out
	}
	// Herabsetzung / Anpassung (§37 Abs. 3 Satz 3 EStG): possible until the end of the 15th month
	// after the year; prepayments below 400 € a year are not set at all (§37 Abs. 5). Only once the
	// year is over: the calculation adds up the wages to date with no projection, so during the year
	// it would set part of a year's income against the whole year's prepayments. And only until the
	// year is assessed: the assessment credits the prepayments (§36 Abs. 2 Nr. 1 EStG), adjusting
	// them then changes nothing.
	if c.Today.Year() <= c.Year.Year || c.Today.After(time.Date(c.Year.Year+2, time.March, 31, 0, 0, 0, 0, time.UTC)) ||
		len(c.assessments()) > 0 {
		return out
	}
	best := c.Result.Chosen(c.Choice())
	owed := best.Total.Sub(best.Withheld) // what the year will cost on top of the withholding
	cites := []Citation{lawCite(srcEStG37Abs3), paramCite("Mindestbetrag Vorauszahlungen", bp.PrepayMinYear)}
	params := map[string]string{"prepaid_eur": money(prepaid), "owed_eur": money(decimal.Max(decimal.Zero, owed).Round(0))}
	switch over := prepaid.Sub(decimal.Max(decimal.Zero, owed)); {
	case over.GreaterThanOrEqual(bp.PrepayMinYear.Value):
		params["over_eur"] = money(over.Round(0))
		// Liquidity, not a tax saving: no Effect (the amount is in the text).
		out = append(out, Draft{Key: "prepay_reduce", Variant: "reduce", Severity: SevHint, Form: FormMain,
			Private: anyPrivate, Cites: cites, Params: params})
	case owed.Sub(prepaid).GreaterThanOrEqual(bp.PrepayMinYear.Value):
		params["gap_eur"] = money(owed.Sub(prepaid).Round(0))
		out = append(out, Draft{Key: "prepay_reduce", Variant: "increase", Severity: SevInfo, Form: FormMain,
			Private: anyPrivate, Cites: cites, Params: params})
	}
	return out
}

// --- R099: Steuerklassen simulation ---

// simClasses are the persons' Steuerklassen as the simulator reads them: the stored setting, else
// the payroll's (a Faktor on the payslip is IV_F).
func (c *RuleContext) simClasses() []string {
	out := make([]string, len(c.Input.Persons))
	for i, pi := range c.Input.Persons {
		if p, ok := c.Person(pi.UserID); ok && p.TaxClass != "" {
			out[i] = p.TaxClass
			continue
		}
		for _, w := range c.Facts.Wages {
			if w.UserID == pi.UserID && w.TaxClass != "" {
				out[i] = w.TaxClass
				if w.Faktor {
					out[i] = "IV_F"
				}
			}
		}
	}
	return out
}

var simRefundLarge = decimal.NewFromInt(1000)

func ruleSteuerklassenSim(c *RuleContext) []Draft {
	bp, ok := BescheidParamsFor(c.Year.Year)
	if !ok || !c.couple() { // tax classes III/V and IV/IV are the spouses' (units.go)
		return nil
	}
	sim := Simulate(c.Params, bp, c.Input, c.simClasses(), nil)
	cur, ok := sim.Scenario(sim.Current)
	if !ok || len(cur.Persons) != 2 {
		return nil
	}
	// The alternative whose withholding is closest to the final tax.
	var alt *ClassScenario
	for i := range sim.Classes {
		s := sim.Classes[i]
		if s.Class == cur.Class || s.Class == SimVIII && cur.Class != SimVIII {
			continue
		}
		if alt == nil || s.Settlement.Abs().LessThan(alt.Settlement.Abs()) {
			alt = &sim.Classes[i]
		}
	}
	if alt == nil {
		return nil
	}
	cites := []Citation{lawCite(srcStKlassen), lawCite(srcEStG39bS7), lawCite(srcEStG39f), lawCite(srcEStG46Nr3a)}
	params := map[string]string{"current": SimLabel(cur.Class), "alt": SimLabel(alt.Class),
		"alt_settlement_eur": money(alt.Settlement.Round(0)), "monthly_eur": money(cur.Settlement.Abs().Div(decimal.NewFromInt(12)).Round(0))}
	switch {
	case cur.Settlement.LessThanOrEqual(bp.PrepayMinYear.Value.Neg()):
		if c.r071Backpay() {
			return nil // R071 iii_v_backpay already says so, from the actual withholding
		}
		params["backpay_eur"] = money(cur.Settlement.Neg().Round(0))
		return []Draft{{Key: "classes_sim", Variant: "backpay", Severity: SevHint, Form: FormMain, Private: !c.shared,
			Cites: cites, Params: params}}
	case cur.Settlement.GreaterThanOrEqual(simRefundLarge) && alt.MonthlyNet.GreaterThan(cur.MonthlyNet):
		params["refund_eur"] = money(cur.Settlement.Round(0))
		params["monthly_gain_eur"] = money(alt.MonthlyNet.Sub(cur.MonthlyNet).Round(0))
		return []Draft{{Key: "classes_sim", Variant: "refund_large", Severity: SevInfo, Form: FormMain, Private: !c.shared,
			Cites: cites, Params: params}}
	}
	return nil
}

// SimLabel names a class combination as people write it.
func SimLabel(c SimClass) string {
	if c == SimFaktor {
		return "IV/IV mit Faktor"
	}
	return string(c)
}

// r071Backpay reports whether R071 raises iii_v_backpay (stored classes III/V, the calculation
// with the actual withholding ends in a back-payment): R099 then adds nothing.
func (c *RuleContext) r071Backpay() bool {
	for _, d := range ruleTaxClasses(c) {
		if d.Variant == "iii_v_backpay" {
			return true
		}
	}
	return false
}
