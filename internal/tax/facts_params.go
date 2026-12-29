package tax

import (
	"maps"
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Parameters with a state (ADR 0006 §7, ADR 0004 §10). Every evaluation records the parameter
// version and state it used on the year (tax_years.params_version, params_state). The engine adds
// three findings of its own, in the core namespace, to what the system drafts:
//
//   - core:PARAMS_PROVISIONAL (info) while a value the year uses is provisional or only proposed.
//     It records the tax the year came to (total_eur) under its version.
//   - core:PARAMS_FINAL (info) once the year's parameter set changed since such a finding or since
//     the year's last evaluation: provisional values became final (NL box 3 rates a year later), or a
//     ministry letter changed a value. It reports the effect against the last provisional
//     calculation when there is one (variant "" when the set became final, "changed" when it is a new
//     provisional one), otherwise only the change ("no_effect"). Its figures are fixed when it first
//     appears and kept until it is dismissed.
//   - core:PARAMS_MISSING (info) from 1 December of the newest year the system has parameters for,
//     on that year: the coming year has none yet, so it cannot be computed.
//
// Years whose system reports a new version are re-evaluated at start through the existing path: the
// nightly evaluation also runs once at start (PeriodicEvaluate, RunOnStart), over every open year and
// member. The German parameters are enacted law, one final set per year (de-2026-11-19), so a German
// household sees core:PARAMS_MISSING only, in December, while the next year's parameters are not
// shipped.

// The engine's parameter findings.
const (
	RuleParamsProvisional = taxsys.CoreNamespace + ":PARAMS_PROVISIONAL"
	RuleParamsFinal       = taxsys.CoreNamespace + ":PARAMS_FINAL"
	RuleParamsMissing     = taxsys.CoreNamespace + ":PARAMS_MISSING"
)

// paramsInput is what the parameter findings of one evaluation are computed from.
type paramsInput struct {
	Year int
	// Params is the set the evaluation uses; Supported the years the system has parameters for.
	Params    taxsys.YearParams
	Supported []taxsys.YearParams
	// StoredVersion is what the year's last evaluation recorded ("" = none since it is recorded).
	StoredVersion string
	// Total is the tax the evaluation comes to (the chosen variant's).
	Total decimal.Decimal
	// Shared: every input is household-visible (Snapshot.Shared); the total is private otherwise.
	Shared bool
	Today  time.Time
	// Findings are the year's findings the viewer sees, every status.
	Findings []Finding
}

// provisional reports whether a value of p is not final.
func provisional(p taxsys.YearParams) bool {
	if p.State != "" && p.State != taxsys.ParamsFinal {
		return true
	}
	for _, np := range p.List {
		if np.State != "" && np.State != taxsys.ParamsFinal {
			return true
		}
	}
	return false
}

// paramsDrafts are the engine's parameter findings of one evaluation.
func paramsDrafts(in paramsInput) []Draft {
	var out []Draft
	cur := in.Params.Version
	year := strconv.Itoa(in.Year)
	if provisional(in.Params) {
		state := in.Params.State
		if state == taxsys.ParamsFinal || state == "" {
			state = taxsys.ParamsProvisional // final as a set, some values still provisional
		}
		out = append(out, Draft{RuleID: RuleParamsProvisional, Key: cur, Severity: SevInfo, Form: FormMain, Private: !in.Shared,
			Params: map[string]string{"year": year, "version": cur, "state": string(state), "total_eur": in.Total.StringFixed(2)}})
	}
	if d, ok := paramsFinalDraft(in, year); ok {
		out = append(out, d)
	}
	if d, ok := paramsMissingDraft(in); ok {
		out = append(out, d)
	}
	return out
}

// paramsFinalDraft is core:PARAMS_FINAL of the year's current set: the stored one while it is not
// resolved (its figures stay those of its first appearance), else a new one when the set changed.
func paramsFinalDraft(in paramsInput, year string) (Draft, bool) {
	cur := in.Params.Version
	var prov *Finding
	for i := range in.Findings {
		f := &in.Findings[i]
		switch {
		case f.RuleID == RuleParamsFinal && f.Key == cur:
			if f.Status == FindingResolved {
				return Draft{}, false
			}
			return Draft{RuleID: RuleParamsFinal, Key: cur, Variant: f.Variant, Severity: SevInfo, Form: FormMain,
				Private: f.Visibility == scope.Private, Params: maps.Clone(f.Params)}, true
		case f.RuleID == RuleParamsProvisional && f.Key != cur && f.Params["total_eur"] != "":
			if prov == nil || f.LastSeenAt.After(prov.LastSeenAt) {
				prov = f
			}
		}
	}
	if prov != nil {
		before, err := decimal.NewFromString(prov.Params["total_eur"])
		if err == nil {
			variant := ""
			if provisional(in.Params) {
				variant = "changed"
			}
			// The effect holds both totals: private when either evaluation read a private input.
			return Draft{RuleID: RuleParamsFinal, Key: cur, Variant: variant, Severity: SevInfo, Form: FormMain,
				Private: prov.Visibility == scope.Private || !in.Shared, Params: map[string]string{"year": year, "from_version": prov.Key,
					"to_version": cur, "effect_eur": in.Total.Sub(before).StringFixed(2)}}, true
		}
	}
	if in.StoredVersion != "" && in.StoredVersion != cur {
		// Nothing private behind it: the household's.
		return Draft{RuleID: RuleParamsFinal, Key: cur, Variant: "no_effect", Severity: SevInfo, Form: FormMain,
			Params: map[string]string{"year": year, "from_version": in.StoredVersion, "to_version": cur}}, true
	}
	return Draft{}, false
}

// paramsMissingDraft is core:PARAMS_MISSING on the newest supported year from its 1 December, while
// the coming year has no parameters.
func paramsMissingDraft(in paramsInput) (Draft, bool) {
	newest := 0
	for _, y := range in.Supported {
		newest = max(newest, y.Year)
	}
	if in.Year != newest || in.Today.Before(time.Date(newest, time.December, 1, 0, 0, 0, 0, time.UTC)) {
		return Draft{}, false
	}
	next := strconv.Itoa(newest + 1)
	return Draft{RuleID: RuleParamsMissing, Key: next, Severity: SevInfo, Form: FormMain,
		Params: map[string]string{"year": next}}, true
}

func init() {
	findingTexts[RuleParamsProvisional] = texts{
		i18n.RU: text{"Налоговые параметры {year} года предварительные",
			"Часть значений, по которым считается {year} год, ещё не окончательная (набор параметров {version}). " +
				"Когда они станут окончательными, год будет пересчитан и вы увидите, как изменился налог."},
		i18n.EN: text{"The {year} tax parameters are provisional",
			"Some values the {year} calculation uses are not final yet (parameter set {version}). " +
				"When they become final, the year is re-computed and you will see how the tax changed."},
	}
	findingTexts[RuleParamsFinal] = texts{
		i18n.RU: text{"Параметры {year} года окончательные: налог изменился на {effect_eur}",
			"Предварительные значения {year} года ({from_version}) стали окончательными ({to_version}). По сравнению с " +
				"последним расчётом на предварительных значениях налог изменился на {effect_eur}; год пересчитан."},
		i18n.EN: text{"The {year} tax parameters are final: your tax changes by {effect_eur}",
			"The provisional values of {year} ({from_version}) became final ({to_version}). Against the last calculation " +
				"with the provisional values the tax changes by {effect_eur}; the year is re-computed."},
	}
	findingTexts[RuleParamsFinal+".changed"] = texts{
		i18n.RU: text{"Параметры {year} года изменились: налог изменился на {effect_eur}",
			"Набор параметров {year} года сменился с {from_version} на {to_version}, часть значений всё ещё " +
				"предварительная. По сравнению с прошлым расчётом налог изменился на {effect_eur}; год пересчитан."},
		i18n.EN: text{"The {year} tax parameters changed: your tax changes by {effect_eur}",
			"The {year} parameter set changed from {from_version} to {to_version}; some values are still provisional. " +
				"Against the previous calculation the tax changes by {effect_eur}; the year is re-computed."},
	}
	findingTexts[RuleParamsFinal+".no_effect"] = texts{
		i18n.RU: text{"Параметры {year} года изменились",
			"Набор параметров {year} года сменился с {from_version} на {to_version} (например, после письма министерства). " +
				"Год пересчитан по новым значениям — сверьте итоги с ожидаемыми."},
		i18n.EN: text{"The {year} tax parameters changed",
			"The {year} parameter set changed from {from_version} to {to_version} (for example after a ministry letter). " +
				"The year is re-computed with the new values: compare the totals with what you expected."},
	}
	findingTexts[RuleParamsMissing] = texts{
		i18n.RU: text{"Налоговых параметров на {year} год пока нет",
			"В этой установке ещё нет налоговых параметров на {year} год, поэтому его нельзя рассчитать. " +
				"Обычно они приходят с обновлением в декабре или январе."},
		i18n.EN: text{"The {year} tax parameters are not available yet",
			"This installation has no tax parameters for {year} yet, so that year cannot be computed. " +
				"They usually arrive with an update in December or January."},
	}
}

// paramsTotal is the tax the evaluation comes to: the chosen variant's total.
func paramsTotal(ev taxsys.Evaluation, settings []byte) decimal.Decimal {
	if ev.Result == nil {
		return decimal.Zero
	}
	return ev.Result.Chosen(settings).Total
}
