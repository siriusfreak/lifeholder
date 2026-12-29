package tax

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type yearRow struct {
	jurisdiction, settings, version, state, assessment string
	advisor                                            bool
}

func readYearRow(t *testing.T, f *fixture, s scope.Scope, year int) yearRow {
	t.Helper()
	var r yearRow
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT jurisdiction, settings::text, COALESCE(params_version, ''),
			COALESCE(params_state, ''), assessment, with_advisor FROM tax_years WHERE year = $1 AND visibility = 'household'`, year).
			Scan(&r.jurisdiction, &r.settings, &r.version, &r.state, &r.assessment, &r.advisor)
	}); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestTaxYearSeamColumns: a year this release creates names its jurisdiction, an evaluation records
// the parameter set it used, and the settings codec keeps the German settings in their columns.
func TestTaxYearSeamColumns(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if got := readYearRow(t, f, a, 2025); got != (yearRow{"DE", "{}", "de-" + ParamsVersion, "final", "auto", false}) {
		t.Errorf("evaluated year = %+v", got)
	}
	y, err := f.svc.UpdateYear(ctx, a, 2025, YearPatch{Assessment: new(ChoiceSeparate), WithAdvisor: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	if y.Assessment != ChoiceSeparate || !y.WithAdvisor || y.Jurisdiction != "DE" || string(y.Settings) != "{}" ||
		y.ParamsVersion != deParamsVersion || y.ParamsState != "final" {
		t.Errorf("updated year = %+v (settings %s)", y, y.Settings)
	}
	if got := readYearRow(t, f, a, 2025); got != (yearRow{"DE", "{}", "de-" + ParamsVersion, "final", "separate", true}) {
		t.Errorf("stored year = %+v", got)
	}
	// A status change alone leaves the settings as they are.
	if _, err := f.svc.UpdateYear(ctx, a, 2025, YearPatch{Status: new(StatusFiled)}); err != nil {
		t.Fatal(err)
	}
	if got := readYearRow(t, f, a, 2025); got.assessment != "separate" || !got.advisor {
		t.Errorf("after a status change = %+v", got)
	}
}

// TestYearNamesItsJurisdiction: since the contract release (T10) a tax year names its jurisdiction
// and its unit; the default 'DE' the previous release's inserts used is gone, and the column checks
// hold.
func TestYearNamesItsJurisdiction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_years (owner_id, household_id, visibility, year)
			VALUES ($1, $2, 'household', 2026)`, a.UserID, a.HouseholdID)
		return err
	}); err == nil || !strings.Contains(err.Error(), "not-null") {
		t.Errorf("a year without its jurisdiction and unit = %v", err)
	}
	if _, err := f.svc.UpdateYear(ctx, a, 2026, YearPatch{Status: new(StatusOpen)}); err != nil {
		t.Fatal(err)
	}
	if got := readYearRow(t, f, a, 2026); got.jurisdiction != "DE" {
		t.Errorf("a new year = %+v", got)
	}
	for _, bad := range []string{`jurisdiction = 'de'`, `jurisdiction = 'DEU'`, `settings = '[]'`, `params_state = 'draft'`,
		`params_version = '` + strings.Repeat("x", 41) + `'`, `tax_unit_id = NULL`} {
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE tax_years SET `+bad+` WHERE year = 2026`)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "check") && !strings.Contains(err.Error(), "not-null") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// TestYearOfAnotherJurisdiction: a year a newer release stored for another tax system (after a
// rollback) is neither listed, computed nor evaluated with German law, and its settings stay; its
// evaluation job ends without an error instead of being retried.
func TestYearOfAnotherJurisdiction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	nl, err := f.svc.UpdateYear(ctx, a, 2026, YearPatch{Status: new(StatusOpen)})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_years SET jurisdiction = 'NL' WHERE year = 2026`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	years, err := f.svc.ListYears(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	for _, y := range years {
		if y.Year == 2026 {
			t.Errorf("listed %+v", y)
		}
	}
	if len(years) != len(SupportedYears())-1 {
		t.Errorf("listed %d years", len(years))
	}
	if _, err := f.svc.Snapshot(ctx, a, 2026); !errors.Is(err, ErrUnsupported) {
		t.Errorf("snapshot = %v", err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("evaluate = %v", err)
	}
	if _, err := f.svc.UpdateYear(ctx, a, 2026, YearPatch{Assessment: new(ChoiceJoint)}); !errors.Is(err, ErrUnsupported) {
		t.Errorf("update = %v", err)
	}
	if _, err := jobstest.Run(t, f.db, NewEvaluateWorker(f.db, f.svc), EvaluateArgs{ScopedArgs: jobs.Scoped(a), YearID: nl.ID},
		nil); err != nil {
		t.Errorf("evaluation job = %v", err)
	}
	if got := readYearRow(t, f, a, 2026); got.version != "" || got.assessment != "auto" {
		t.Errorf("the year was touched: %+v", got)
	}
	// The German years stay usable.
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Errorf("a German year: %v", err)
	}
}
