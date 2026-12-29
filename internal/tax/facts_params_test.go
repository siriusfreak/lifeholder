package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

func paramDraft(ds []Draft, rule string) (Draft, bool) {
	for _, d := range ds {
		if d.RuleID == rule {
			return d, true
		}
	}
	return Draft{}, false
}

func TestParamsDrafts(t *testing.T) {
	dec := decimal.RequireFromString
	final := taxsys.YearParams{Year: 2026, Version: "nl-2026.2", State: taxsys.ParamsFinal}
	prov := taxsys.YearParams{Year: 2026, Version: "nl-2026.1", State: taxsys.ParamsProvisional}
	supported := []taxsys.YearParams{{Year: 2025}, {Year: 2026}}
	nov := time.Date(2026, 11, 30, 23, 0, 0, 0, time.UTC)
	dec1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// A provisional set: the finding, private when the inputs are, with the year's total.
	ds := paramsDrafts(paramsInput{Year: 2026, Params: prov, Supported: supported, Total: dec("5000"), Today: nov})
	p, ok := paramDraft(ds, RuleParamsProvisional)
	if !ok || len(ds) != 1 || p.Key != "nl-2026.1" || !p.Private || p.Params["total_eur"] != "5000.00" || p.Severity != SevInfo ||
		p.Params["state"] != "provisional" {
		t.Fatalf("provisional: %+v", ds)
	}
	// A final set with one value still provisional counts as provisional.
	mixed := final
	mixed.List = []taxsys.NamedParam{{Key: "box3.bank_rate", State: taxsys.ParamsProvisional}}
	if ds := paramsDrafts(paramsInput{Year: 2026, Params: mixed, Supported: supported, Shared: true, Today: nov}); len(ds) != 1 ||
		ds[0].Private || ds[0].Params["state"] != "provisional" {
		t.Errorf("a provisional value: %+v", ds)
	}

	// The set became final: the effect against the last provisional total, private as that was.
	stored := []Finding{{RuleID: RuleParamsProvisional, Key: "nl-2026.1", Visibility: scope.Private, Status: FindingOpen,
		Params: map[string]string{"total_eur": "5000.00"}, LastSeenAt: nov}}
	ds = paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.1", Total: dec("4988"),
		Shared: true, Today: nov, Findings: stored})
	f, ok := paramDraft(ds, RuleParamsFinal)
	if !ok || len(ds) != 1 || f.Variant != "" || f.Key != "nl-2026.2" || !f.Private || f.Params["effect_eur"] != "-12.00" ||
		f.Params["from_version"] != "nl-2026.1" || f.Params["to_version"] != "nl-2026.2" {
		t.Fatalf("final: %+v", ds)
	}
	// A household provisional total, but this evaluation read a private input: its effect is private.
	shared := []Finding{{RuleID: RuleParamsProvisional, Key: "nl-2026.1", Visibility: scope.Household, Status: FindingOpen,
		Params: map[string]string{"total_eur": "5000.00"}, LastSeenAt: nov}}
	for _, c := range []struct {
		shared, private bool
	}{{true, false}, {false, true}} {
		ds := paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.1",
			Total: dec("4988"), Shared: c.shared, Today: nov, Findings: shared})
		if f, ok := paramDraft(ds, RuleParamsFinal); !ok || f.Private != c.private {
			t.Errorf("household provisional total, shared inputs %v: %+v", c.shared, ds)
		}
	}
	title, detail := RenderFinding(Finding{RuleID: f.RuleID, Variant: f.Variant, Params: f.Params}, LocaleEN)
	if title != "The 2026 tax parameters are final: your tax changes by −€12.00" {
		t.Errorf("title %q", title)
	}
	if detail == "" {
		t.Error("no detail")
	}
	// Once stored it keeps its figures (a later total does not move them) until it is resolved.
	kept := append(stored, Finding{RuleID: RuleParamsFinal, Key: "nl-2026.2", Visibility: scope.Private, Status: FindingDismissed,
		Params: f.Params})
	ds = paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.2", Total: dec("9999"),
		Today: nov, Findings: kept})
	if f2, ok := paramDraft(ds, RuleParamsFinal); !ok || f2.Params["effect_eur"] != "-12.00" || !f2.Private {
		t.Errorf("kept: %+v", ds)
	}
	kept[1].Status = FindingResolved
	if _, ok := paramDraft(paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.2",
		Today: nov, Findings: kept}), RuleParamsFinal); ok {
		t.Error("a resolved one comes back")
	}
	// A new provisional set after a provisional one: "changed", with the effect.
	prov3 := taxsys.YearParams{Year: 2026, Version: "nl-2026.3", State: taxsys.ParamsProvisional}
	ds = paramsDrafts(paramsInput{Year: 2026, Params: prov3, Supported: supported, StoredVersion: "nl-2026.1", Total: dec("5100"),
		Today: nov, Findings: stored})
	if f, ok := paramDraft(ds, RuleParamsFinal); !ok || f.Variant != "changed" || f.Params["effect_eur"] != "100.00" || len(ds) != 2 {
		t.Errorf("changed: %+v", ds)
	}
	// A final set changed without a provisional total (a ministry letter): the household's, no effect.
	ds = paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.0", Today: nov})
	if f, ok := paramDraft(ds, RuleParamsFinal); !ok || f.Variant != "no_effect" || f.Private || f.Params["effect_eur"] != "" {
		t.Errorf("no effect: %+v", ds)
	}
	// Nothing changed, nothing to say.
	if ds := paramsDrafts(paramsInput{Year: 2026, Params: final, Supported: supported, StoredVersion: "nl-2026.2", Today: nov}); len(ds) != 0 {
		t.Errorf("unchanged: %+v", ds)
	}

	// From 1 December on the newest year: the coming year's parameters are missing.
	for _, c := range []struct {
		year  int
		today time.Time
		want  bool
	}{{2026, nov, false}, {2026, dec1, true}, {2026, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), true}, {2025, dec1, false}} {
		ds := paramsDrafts(paramsInput{Year: c.year, Params: final, Supported: supported, StoredVersion: final.Version, Today: c.today})
		m, ok := paramDraft(ds, RuleParamsMissing)
		if ok != c.want || (ok && (m.Key != "2027" || m.Private || m.Params["year"] != "2027")) {
			t.Errorf("%d on %s: %+v", c.year, c.today.Format(time.DateOnly), ds)
		}
	}
	for _, rule := range []string{RuleParamsProvisional, RuleParamsFinal, RuleParamsMissing} {
		if !taxsys.ValidRuleID(rule) {
			t.Errorf("%s is no rule id the table takes", rule)
		}
	}
}

// Through the service: a German year evaluated in December of its year gets core:PARAMS_MISSING
// for both members (one household finding), a stored older parameter version gets the "changed"
// finding once and keeps it, and January leaves the missing one standing while 2027 has none.
func TestParamsFindingsThroughEvaluate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.clock.Set(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	for _, s := range []scope.Scope{a, b} {
		if _, err := f.svc.Evaluate(ctx, s, 2026, "system"); err != nil {
			t.Fatal(err)
		}
	}
	find := func(s scope.Scope, year int, rule string) []Finding {
		fs, _, err := f.svc.Findings(ctx, s, year, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []Finding
		for _, x := range fs {
			if x.RuleID == rule {
				out = append(out, x)
			}
		}
		return out
	}
	for _, s := range []scope.Scope{a, b} {
		m := find(s, 2026, RuleParamsMissing)
		if len(m) != 1 || m[0].Key != "2027" || m[0].Visibility != scope.Household || m[0].Severity != SevInfo {
			t.Fatalf("missing for %v: %+v", s.UserID, m)
		}
		if title, _ := RenderFinding(m[0], LocaleRU); title != "Налоговых параметров на 2027 год пока нет" {
			t.Errorf("title %q", title)
		}
	}
	if len(find(a, 2025, RuleParamsMissing)) != 0 {
		t.Error("2025 is not the newest year")
	}

	// A year last evaluated under an older German parameter version.
	f.db.MustExec(t, a, `UPDATE tax_years SET params_version = 'de-2026-01-01' WHERE year = 2026`)
	if _, err := f.svc.Evaluate(ctx, a, 2026, "system"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, b, 2026, "system"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{a, b} {
		c := find(s, 2026, RuleParamsFinal)
		if len(c) != 1 || c[0].Variant != "no_effect" || c[0].Params["from_version"] != "de-2026-01-01" ||
			c[0].Params["to_version"] != deParamsVersion || c[0].Visibility != scope.Household {
			t.Fatalf("changed for %v: %+v", s.UserID, c)
		}
	}
	f.clock.Set(time.Date(2027, 1, 10, 10, 0, 0, 0, time.UTC))
	if _, err := f.svc.Evaluate(ctx, a, 2026, "system"); err != nil {
		t.Fatal(err)
	}
	if len(find(a, 2026, RuleParamsFinal)) != 1 || len(find(a, 2026, RuleParamsMissing)) != 1 {
		t.Errorf("January: %+v", find(a, 2026, RuleParamsFinal))
	}
	if id := find(a, 2026, RuleParamsFinal)[0].ID; id == uuid.Nil {
		t.Error("no id")
	}
}
