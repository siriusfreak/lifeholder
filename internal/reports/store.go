package reports

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// loadPrefs reads the caller's own settings (RLS: report_prefs is private), defaults when unsaved.
func loadPrefs(ctx context.Context, tx pgx.Tx) (Prefs, error) {
	p := Prefs{MonthlyTask: true}
	err := tx.QueryRow(ctx, `SELECT monthly_task FROM report_prefs WHERE owner_id = lh_user_id()`).Scan(&p.MonthlyTask)
	if errors.Is(err, pgx.ErrNoRows) {
		return Prefs{MonthlyTask: true}, nil
	}
	return p, err
}

func savePrefs(ctx context.Context, tx pgx.Tx, sc scope.Scope, p Prefs) error {
	_, err := tx.Exec(ctx, `INSERT INTO report_prefs (owner_id, household_id, monthly_task) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id) DO UPDATE SET monthly_task = EXCLUDED.monthly_task`, sc.UserID, sc.HouseholdID, p.MonthlyTask)
	return err
}

// userLocale is the caller's UI language (en unless ru).
func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}
