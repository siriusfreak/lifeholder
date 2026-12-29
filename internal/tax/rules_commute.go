package tax

import (
	"maps"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Findings of the workdays track (roadmap #5, wave 1-D): how far the person's Werbungskosten are
// from the Arbeitnehmer-Pauschbetrag (T04), days with both a trip and home office (T03), the
// Kontoführungspauschale (T06) and meal allowances for business trips (T10). Union fees by union are
// in rules_union.go (T05). Employer commuting payments (LStB lines 17 and 18, T02) are R017 in
// rules_jobticket.go. Ids R060–R069 keep clear of the R01x range other tracks extend.

// workRules is appended to the catalogue (rules.go Rules).
func workRules() []Rule {
	return []Rule{
		{"R060", rulePauschbetragGap},
		{"R061", ruleWorkdayConflicts},
		{"R062", ruleKontofuehrung},
		{"R064", ruleUnionFees},
		{"R065", ruleVerpflegung},
		{"R134", ruleCalendarCompleteness},
	}
}

// workRuleVariants lists every variant the rules above produce (TestTextsComplete).
var workRuleVariants = map[string][]string{
	"R060": {"gap", "gap_union"},
	"R061": {"", "no_other"},
	"R062": {"", "if_accepted"},
	"R064": {"on_top", "in_wk"},
	"R065": {""},
	"R134": {"payslip", "payslip_capped", "few_marked"},
}

func init() { maps.Copy(findingTexts, workTexts) }

// extraParams returns the snapshot year's extra parameters (zero values for an unknown year).
func (c *RuleContext) extraParams() (ExtraParams, bool) { return ExtraParamsFor(c.Params.Year) }

// workdayFacts returns the person's workday summary from the calendar, if any.
func (c *RuleContext) workdayFacts(user uuid.UUID) (WorkdaySummary, bool) {
	for _, w := range c.Facts.Workdays {
		if w.UserID == user {
			return w, true
		}
	}
	return WorkdaySummary{}, false
}

// --- R060: distance to the Arbeitnehmer-Pauschbetrag (T04) ---

// PauschbetragGap is one person's Werbungskosten against the lump sum.
type PauschbetragGap struct {
	UserID uuid.UUID
	// Actual are the Werbungskosten that count against the lump sum: Entfernungspauschale after the
	// employer's commuting payments, Homeoffice-Tagespauschale, confirmed items (and, before 2026,
	// union fees).
	Actual   decimal.Decimal
	Lump     decimal.Decimal
	Left     decimal.Decimal // Lump − Actual, zero once above
	Employer decimal.Decimal // LStB lines 17 + 18 set off against the Entfernungspauschale
	UnionTop decimal.Decimal // union fees deducted on top of the lump sum (from 2026)
}

// PauschbetragGaps computes the gap for every person of a calculation (in the order of in).
func PauschbetragGaps(p Params, in Input, res Result) []PauschbetragGap {
	out := make([]PauschbetragGap, len(in.Persons))
	lump := p.ArbeitnehmerPauschbetrag.Value
	for i, pi := range in.Persons {
		r := res.Persons[i]
		g := PauschbetragGap{UserID: pi.UserID, Actual: r.WKActual, Lump: lump,
			Left: decimal.Max(decimal.Zero, lump.Sub(r.WKActual)), Employer: pi.TaxFreeCommute.Add(pi.FlatTaxedCommute),
			UnionTop: decimal.Zero}
		if p.UnionFeesOnTop {
			g.UnionTop = pi.UnionFees
		}
		out[i] = g
	}
	return out
}

// PauschbetragGaps is PauschbetragGaps for the rule context's calculation.
func (c *RuleContext) PauschbetragGaps() []PauschbetragGap {
	return PauschbetragGaps(c.Params, c.Input, c.Result)
}

func rulePauschbetragGap(c *RuleContext) []Draft {
	var out []Draft
	for i, g := range c.PauschbetragGaps() {
		pi := c.Input.Persons[i]
		r := c.Result.Persons[i]
		if !pi.Gross.IsPositive() || !g.Left.IsPositive() {
			continue // no wages, or itemised (R012 says so)
		}
		variant := "gap"
		if g.UnionTop.IsPositive() {
			variant = "gap_union"
		}
		out = append(out, Draft{Key: pi.UserID.String(), Variant: variant, Severity: SevInfo, Form: FormN,
			Person: uid(pi.UserID), Private: !c.shared || private(workdayVis(c, pi.UserID)...),
			Params: map[string]string{"person": c.Persons[i].DisplayName, "actual_eur": money(g.Actual),
				"lump_eur": money(g.Lump), "left_eur": money(g.Left), "entfernung_eur": money(r.Entfernung),
				"homeoffice_eur": money(r.Homeoffice), "other_eur": money(pi.WorkExpenses),
				"employer_eur": money(g.Employer), "union_eur": money(g.UnionTop)},
			Cites: []Citation{paramCite("Arbeitnehmer-Pauschbetrag", c.Params.ArbeitnehmerPauschbetrag),
				lawCite(Source{"§9a Satz 1 Nr. 1 Buchst. a EStG", "https://www.gesetze-im-internet.de/estg/__9a.html", true})}})
	}
	return out
}

// --- R061: days with both a trip and home office (T03) ---

func ruleWorkdayConflicts(c *RuleContext) []Draft {
	var out []Draft
	for _, w := range c.Facts.Workdays {
		i := c.personIndex(w.UserID)
		if i < 0 || w.ConflictDays == 0 {
			continue
		}
		variant := ""
		if w.NoOtherWorkplace {
			variant = "no_other"
		}
		out = append(out, Draft{Key: w.UserID.String(), Variant: variant, Severity: SevHint, Form: FormN,
			Person: uid(w.UserID), Private: w.Visibility != scope.Household,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "days": strconv.Itoa(w.ConflictDays)},
			Cites:  []Citation{lawCite(srcHomeoffice), paramCite("Homeoffice-Pauschale", c.Params.HomeofficePerDay)}})
	}
	return out
}

// --- R062: Kontoführungspauschale (T06) ---

// KontofuehrungKey is the origin key of the suggested Kontoführungspauschale item of a person.
func KontofuehrungKey(user uuid.UUID) string { return "kontofuehrung:" + user.String() }

// noProofNeeded reports whether an item is a flat amount the Finanzamt accepts without evidence.
func noProofNeeded(it Item) bool {
	return strings.HasPrefix(it.OriginKey, "kontofuehrung:") || medicalNoProof(it) || isTripsRegisterItem(it)
}

func ruleKontofuehrung(c *RuleContext) []Draft {
	x, ok := c.extraParams()
	if !ok {
		return nil
	}
	flat := x.Kontofuehrung.Value
	var out []Draft
	for i, pi := range c.Input.Persons {
		key := KontofuehrungKey(pi.UserID)
		if !pi.Gross.IsPositive() || c.decided(key) {
			continue
		}
		r := c.Result.Persons[i]
		lump := c.Params.ArbeitnehmerPauschbetrag.Value
		// Worth claiming only when the Werbungskosten (with it) beat the lump sum — now, or once the
		// person's other pending suggestions (R036 work shares, register lines, ...) are accepted
		// (§9.82): the pending ones are offered together, so the flat amount must not wait for them.
		pending, _, pendPriv := c.suggestedWK(pi.UserID)
		if st, ok := c.origin(key); ok && st == ItemSuggested {
			pending = pending.Sub(flat) // its own suggestion is among them
		}
		variant := ""
		switch {
		case r.WKActual.Add(flat).GreaterThan(lump):
		case pending.IsPositive() && r.WKActual.Add(pending).Add(flat).GreaterThan(lump):
			variant = "if_accepted"
		default:
			continue
		}
		effect := c.Saving(func(in *Input) { in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(flat) })
		if variant != "" { // the flat amount's share of the gain once everything pending counts
			effect = c.Saving(func(in *Input) { in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(pending).Add(flat) }).
				Sub(c.Saving(func(in *Input) { in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(pending) }))
		}
		out = append(out, Draft{Key: pi.UserID.String(), Variant: variant, Severity: SevHint, Form: FormN, Person: uid(pi.UserID),
			Effect: positive(effect), Private: !c.shared || (variant != "" && pendPriv),
			Params: map[string]string{"person": c.Persons[i].DisplayName, "amount_eur": money(flat)},
			// Anlage N 2025 Zeile 62 names Kontoführungsgebühren among the weitere Werbungskosten (Kz 380).
			Cites: []Citation{paramCite("Kontoführungspauschale", x.Kontofuehrung), lawCite(srcAnlageN2025)},
			Suggest: c.suggestion(ItemDraft{Person: uid(pi.UserID), Category: CatWKOther, Description: "Kontoführungspauschale",
				Amount: flat, OriginKey: key, Private: !c.shared, Kz: kzWKOther})})
	}
	return out
}

// --- R065: Verpflegungsmehraufwand for business trips (T10) ---

// mealAllowance is the statutory maximum for one trip: a one-day trip counts as more than 8 hours
// away, a longer one has a day of arrival and of departure at the partial rate and full days in
// between. Trips beyond three months at one place are not detected; employer reimbursements
// (§3 Nr. 16) are not known and reduce it.
func mealAllowance(x ExtraParams, days int) decimal.Decimal {
	switch {
	case days <= 0:
		return decimal.Zero
	case days == 1:
		return x.VerpflegungPartial.Value
	}
	return x.VerpflegungPartial.Value.Mul(decimal.NewFromInt(2)).Add(x.VerpflegungFull.Value.Mul(decimal.NewFromInt(int64(days - 2))))
}

func ruleVerpflegung(c *RuleContext) []Draft {
	x, ok := c.extraParams()
	if !ok {
		return nil
	}
	var out []Draft
	for _, w := range c.Facts.Workdays {
		i := c.personIndex(w.UserID)
		if i < 0 || len(w.Trips) == 0 || !c.Input.Persons[i].Gross.IsPositive() || c.tripsRegistered(w.UserID) {
			continue // the trips register (R100) covers them with their costs
		}
		total, days := decimal.Zero, 0
		for _, t := range w.Trips {
			total = total.Add(mealAllowance(x, t.Days))
			days += t.Days
		}
		effect := c.Saving(func(in *Input) { in.Persons[i].WorkExpenses = in.Persons[i].WorkExpenses.Add(total) })
		out = append(out, Draft{Key: w.UserID.String(), Severity: SevHint, Form: FormN, Person: uid(w.UserID),
			Effect: positive(effect), Private: w.Visibility != scope.Household,
			Params: map[string]string{"person": c.Persons[i].DisplayName, "trips": strconv.Itoa(len(w.Trips)),
				"days": strconv.Itoa(days), "amount_eur": money(total)},
			Cites: []Citation{paramCite("Verpflegungsmehraufwand > 8 h", x.VerpflegungPartial),
				paramCite("Verpflegungsmehraufwand 24 h", x.VerpflegungFull)}})
	}
	return out
}

var workTexts = map[string]texts{
	"R060.gap": {
		i18n.RU: text{"{person}: до Pauschbetrag осталось {left_eur}", "Werbungskosten сейчас {actual_eur} из {lump_eur}: Entfernungspauschale {entfernung_eur} (уже за вычетом {employer_eur} от работодателя, LStB строки 17–18), Homeoffice {homeoffice_eur}, прочие {other_eur}. Пока сумма ниже Pauschbetrag, отдельные расходы налог не уменьшают."},
		i18n.EN: text{"{person}: {left_eur} left to the lump sum", "Werbungskosten are {actual_eur} of {lump_eur}: Entfernungspauschale {entfernung_eur} (after {employer_eur} from the employer, LStB lines 17–18), home office {homeoffice_eur}, other {other_eur}. Below the Pauschbetrag, single expenses do not lower the tax."},
	},
	"R060.gap_union": {
		i18n.RU: text{"{person}: до Pauschbetrag осталось {left_eur}", "Werbungskosten сейчас {actual_eur} из {lump_eur}: Entfernungspauschale {entfernung_eur} (за вычетом {employer_eur} от работодателя), Homeoffice {homeoffice_eur}, прочие {other_eur}. Профсоюзные взносы {union_eur} с 2026 года вычитаются сверх Pauschbetrag и уже учтены."},
		i18n.EN: text{"{person}: {left_eur} left to the lump sum", "Werbungskosten are {actual_eur} of {lump_eur}: Entfernungspauschale {entfernung_eur} (after {employer_eur} from the employer), home office {homeoffice_eur}, other {other_eur}. Union fees of {union_eur} are deducted on top of the Pauschbetrag from 2026 and already counted."},
	},
	"R061": {
		i18n.RU: text{"{person}: {days} дн. с поездкой и homeoffice одновременно", "В календаре в эти дни есть и офис/командировка, и homeoffice. По §4 Abs. 5 Nr. 6c EStG Tagespauschale положена только за день, когда вы в основном работали дома и не ездили на первое место работы: день с офисом считается офисным, короткая встреча вне дома оставляет день домашним. Проверьте дни в обзоре рабочих дней."},
		i18n.EN: text{"{person}: {days} days with both a trip and home office", "The calendar shows office or a business trip and home office on these days. Under §4 Abs. 5 Nr. 6c EStG the Tagespauschale is due only for a day worked mainly at home without visiting the first place of work: an office day counts as office, a short appointment away keeps the day at home. Check the days in the workday review."},
	},
	"R061.no_other": {
		i18n.RU: text{"{person}: {days} дн. с поездкой и homeoffice — Tagespauschale сохраняется", "Вы указали, что другого рабочего места нет: тогда Tagespauschale положена и в дни с поездкой в офис или командировкой (§4 Abs. 5 Nr. 6c Satz 3 EStG). Финансовое ведомство может попросить подтверждение работодателя."},
		i18n.EN: text{"{person}: {days} days with a trip and home office — Tagespauschale kept", "You stated that no other workplace is available, so the Tagespauschale also applies on days with a trip to the office or a business trip (§4 Abs. 5 Nr. 6c Satz 3 EStG). The Finanzamt may ask for an employer's confirmation."},
	},
	"R062": {
		i18n.RU: text{"{person}: Kontoführungspauschale {amount_eur}", "Werbungskosten выше Pauschbetrag: добавьте Kontoführungspauschale {amount_eur} в weitere Werbungskosten. Финансовое ведомство принимает её без доказательств."},
		i18n.EN: text{"{person}: Kontoführungspauschale {amount_eur}", "Werbungskosten exceed the lump sum: add the {amount_eur} Kontoführungspauschale to the other Werbungskosten. The Finanzamt accepts it without proof."},
	},
	"R062.if_accepted": {
		i18n.RU: text{"{person}: Kontoführungspauschale {amount_eur}", "С ожидающими решения предложениями (рабочая доля страховок, покупки) Werbungskosten превысят Pauschbetrag: примите их вместе с Kontoführungspauschale {amount_eur} — она идёт в weitere Werbungskosten (Anlage N, Kz 380) без доказательств."},
		i18n.EN: text{"{person}: Kontoführungspauschale {amount_eur}", "With the suggestions still waiting for a decision (work share of insurances, purchases) the Werbungskosten exceed the lump sum: accept them together with the {amount_eur} Kontoführungspauschale — it goes into the other Werbungskosten (Anlage N, Kz 380) without proof."},
	},
	"R064.on_top": {
		i18n.RU: text{"{person}: профсоюзные взносы {amount_eur} — сверх Pauschbetrag", "{unions}. С 2026 года Gewerkschaftsbeiträge вычитаются дополнительно к Arbeitnehmer-Pauschbetrag (§9a EStG в ред. StÄndG 2025), даже если остальные расходы ниже 1 230 €. Подтверждено: {confirmed_eur}."},
		i18n.EN: text{"{person}: union fees of {amount_eur} — on top of the lump sum", "{unions}. From 2026 Gewerkschaftsbeiträge are deducted in addition to the Arbeitnehmer-Pauschbetrag (§9a EStG as amended by the StÄndG 2025), even when other expenses stay below €1,230. Confirmed: {confirmed_eur}."},
	},
	"R064.in_wk": {
		i18n.RU: text{"{person}: профсоюзные взносы {amount_eur}", "{unions}. До 2026 года Gewerkschaftsbeiträge входят в Werbungskosten и помогают только вместе с остальными расходами выше Pauschbetrag. Подтверждено: {confirmed_eur}."},
		i18n.EN: text{"{person}: union fees of {amount_eur}", "{unions}. Before 2026 Gewerkschaftsbeiträge are part of the Werbungskosten and help only when all expenses together exceed the lump sum. Confirmed: {confirmed_eur}."},
	},
	"R065": {
		i18n.RU: text{"{person}: Verpflegungsmehraufwand до {amount_eur}", "В календаре {trips} командировок, {days} дней. По 14 € за однодневную (больше 8 часов вне дома) и за дни приезда/отъезда, 28 € за полные дни (§9 Abs. 4a EStG). Многодневной считается только поездка с ночёвкой (многодневное событие или ваша отметка), встречи в соседние дни — отдельные однодневные. Вычтите то, что работодатель возместил без налога (§3 Nr. 16), и проверьте, что поездки были дольше 8 часов с дорогой."},
		i18n.EN: text{"{person}: Verpflegungsmehraufwand up to {amount_eur}", "The calendar shows {trips} business trips, {days} days. €14 per one-day trip (over 8 hours away) and per day of arrival/departure, €28 per full day (§9 Abs. 4a EStG). Only a trip with an overnight stay (a multi-day event or your own record) spans several days; appointments on consecutive days are separate one-day trips. Subtract what the employer reimbursed tax-free (§3 Nr. 16) and check that the trips lasted over 8 hours including travel."},
	},
}
