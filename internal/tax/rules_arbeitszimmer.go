package tax

import (
	"strconv"

	"github.com/shopspring/decimal"
)

// Findings of the häusliches Arbeitszimmer (§9.74), all about the viewer's own setup and always
// private (the setup, the answers and the costs are the person's alone):
//
//	R120 — many days at home and no setup: an Arbeitszimmer may beat the Tagespauschale.
//	R121 — the setup needs the person: unanswered questions, a «no», or workdays that do not back
//	       the Mittelpunkt answer (BMF Rn. 14).
//	R122 — the chosen option (actual costs, the pro-rata Jahrespauschale or the Tagespauschale) and
//	       what it saves; the Anlage N line.

func arbeitszimmerRules() []Rule {
	return []Rule{
		{"R120", ruleAZPossible},
		{"R121", ruleAZSetup},
		{"R122", ruleAZChosen},
	}
}

// azRuleVariants lists every variant the rules above produce (TestTextsComplete).
var azRuleVariants = map[string][]string{
	"R120": {"", "actual_only"},
	"R121": {"incomplete", "not_qualified", "evidence"},
	"R122": {AZVariantActual, AZVariantPauschale, AZVariantTages},
}

// azMinHomeDays: fewer home days than this make an Arbeitszimmer hint noise.
const azMinHomeDays = 100

func (c *RuleContext) azPerson() (AZEvaluation, int, bool) {
	az := c.Facts.AZ
	if az == nil || az.UserID != c.Viewer {
		return AZEvaluation{}, -1, false
	}
	i := c.personIndex(az.UserID)
	if i < 0 || !c.Input.Persons[i].Gross.IsPositive() {
		return AZEvaluation{}, -1, false
	}
	return *az, i, true
}

func azCites(e AZEvaluation) []Citation {
	return []Citation{lawCite(srcEStG4Nr6b), lawCite(srcEStG4Nr6c), lawCite(srcBMFAZ2023),
		paramCite("Jahrespauschale Arbeitszimmer", e.Params.Jahrespauschale),
		paramCite("Tagespauschale", e.Params.TagesPerDay)}
}

func ruleAZPossible(c *RuleContext) []Draft {
	e, i, ok := c.azPerson()
	if !ok || e.Setup != nil || !e.EvidenceKnown || !e.EvidenceSupports || e.HomeDays < azMinHomeDays {
		return nil
	}
	saving := c.Saving(func(in *Input) {
		in.Persons[i].Arbeitszimmer, in.Persons[i].ArbeitszimmerDays = e.Params.Jahrespauschale.Value, e.AllHomeDays
	})
	variant := ""
	if !saving.IsPositive() {
		variant = "actual_only"
	}
	_, tages := e.Params.tagesFor(e.AllHomeDays)
	return []Draft{{Key: e.UserID.String(), Variant: variant, Severity: SevHint, Form: FormN, Person: uid(e.UserID),
		Effect: positive(saving), Private: true, Cites: azCites(e),
		Params: map[string]string{"person": c.Persons[i].DisplayName, "home_days": strconv.Itoa(e.HomeDays),
			"share_pct":     e.HomeShare.Mul(decimal.NewFromInt(100)).Round(0).String(),
			"pauschale_eur": money(e.Params.Jahrespauschale.Value), "tages_eur": money(tages)}}}
}

func ruleAZSetup(c *RuleContext) []Draft {
	e, i, ok := c.azPerson()
	if !ok || e.Setup == nil {
		return nil
	}
	s := e.Setup
	d := Draft{Key: e.UserID.String(), Form: FormN, Person: uid(e.UserID), Private: true, Cites: azCites(e),
		Params: map[string]string{"person": c.Persons[i].DisplayName}}
	no := (s.ExclusiveUse != nil && !*s.ExclusiveUse) || (s.NotPassage != nil && !*s.NotPassage) || s.Mittelpunkt == AZMittelpunktNo
	switch {
	case no:
		d.Variant, d.Severity = "not_qualified", SevInfo
	case !e.Ready:
		d.Variant, d.Severity = "incomplete", SevAction
		if best := e.bestPossible(); best.Key != AZVariantTages {
			base := c.Input.Clone()
			with := base.Clone()
			with.Persons[i].Arbeitszimmer, with.Persons[i].ArbeitszimmerDays = best.Arbeitszimmer, e.InMonthsDays
			d.Effect = positive(c.total(base).Sub(c.total(with)).Round(0))
		}
	case s.SameWork != nil && *s.SameWork && e.EvidenceKnown && !e.EvidenceSupports:
		d.Variant, d.Severity = "evidence", SevWarn
		d.Params["home_days"], d.Params["away_days"] = strconv.Itoa(e.HomeDays), strconv.Itoa(e.OfficeDays+e.TripDays)
		d.Params["share_pct"] = e.HomeShare.Mul(decimal.NewFromInt(100)).Round(0).String()
	default:
		return nil
	}
	return []Draft{d}
}

func ruleAZChosen(c *RuleContext) []Draft {
	e, i, ok := c.azPerson()
	if !ok || e.Setup == nil || !e.Ready {
		return nil
	}
	var effect decimal.Decimal
	if e.Applies() {
		effect = c.Worth(func(in *Input) {
			in.Persons[i].Arbeitszimmer, in.Persons[i].ArbeitszimmerDays = decimal.Zero, 0
		})
	}
	// The options' totals include the Tagespauschale of the other months; *_room_eur are the
	// Arbeitszimmer parts alone.
	var actual, pausch, actualRoom, pauschRoom decimal.Decimal
	for _, v := range e.Variants {
		switch v.Key {
		case AZVariantActual:
			actual, actualRoom = v.Total, v.Arbeitszimmer
		case AZVariantPauschale:
			pausch, pauschRoom = v.Total, v.Arbeitszimmer
		}
	}
	cites := append(azCites(e), Citation{Kind: "law", Label: e.Params.Form.Label, URL: e.Params.Form.URL})
	return []Draft{{Key: e.UserID.String(), Variant: e.Chosen.Key, Severity: SevInfo, Form: FormN, Person: uid(e.UserID),
		Effect: positive(effect), Private: true, Cites: cites,
		Params: map[string]string{"person": c.Persons[i].DisplayName, "amount_eur": money(e.Chosen.Arbeitszimmer),
			"months": strconv.Itoa(e.MonthsCount), "tages_days": strconv.Itoa(e.Chosen.TagesDays),
			"tages_eur": money(e.Chosen.Tages), "actual_eur": money(actual), "pauschale_eur": money(pausch),
			"actual_room_eur": money(actualRoom), "pauschale_room_eur": money(pauschRoom),
			"tages_only_eur": money(e.Variants[0].Total), "total_eur": money(e.Chosen.Total), "kz": e.Params.Kz}}}
}
