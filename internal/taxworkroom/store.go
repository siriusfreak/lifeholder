package taxworkroom

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// tax_arbeitszimmer (migration 20270121010000): one private row per person and year.

// Store is the SQL of tax_arbeitszimmer (port.Store).
type Store struct{}

var _ port.Store = Store{}

// Setup reads the caller's own setup of a year (nil: none). RLS keeps it to the owner; the owner
// filter makes that explicit.
func (Store) Setup(ctx context.Context, tx pgx.Tx, year int) (*port.Setup, error) {
	s := port.Setup{Year: year}
	var periods, costs, overrides []byte
	err := tx.QueryRow(ctx, `SELECT periods, exclusive_use, not_passage, same_work, mittelpunkt, shared_pct, costs, overrides
		FROM tax_arbeitszimmer WHERE owner_id = lh_user_id() AND year = $1`, year).
		Scan(&periods, &s.ExclusiveUse, &s.NotPassage, &s.SameWork, &s.Mittelpunkt, &s.SharedPct, &costs, &overrides)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, f := range []struct {
		raw []byte
		dst any
	}{{periods, &s.Periods}, {costs, &s.Costs}, {overrides, &s.Overrides}} {
		if err := json.Unmarshal(f.raw, f.dst); err != nil {
			return nil, err
		}
	}
	s.Normalise()
	return &s, nil
}

// Put creates or replaces the caller's setup of s.Year.
func (Store) Put(ctx context.Context, tx pgx.Tx, sc scope.Scope, s port.Setup) error {
	s.Normalise()
	periods, err := json.Marshal(s.Periods)
	if err != nil {
		return err
	}
	costs, err := json.Marshal(s.Costs)
	if err != nil {
		return err
	}
	overrides, err := json.Marshal(s.Overrides)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO tax_arbeitszimmer (owner_id, household_id, year, periods, exclusive_use, not_passage,
			same_work, mittelpunkt, shared_pct, costs, overrides)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (owner_id, year) DO UPDATE SET periods = EXCLUDED.periods, exclusive_use = EXCLUDED.exclusive_use,
			not_passage = EXCLUDED.not_passage, same_work = EXCLUDED.same_work, mittelpunkt = EXCLUDED.mittelpunkt,
			shared_pct = EXCLUDED.shared_pct, costs = EXCLUDED.costs, overrides = EXCLUDED.overrides`,
		sc.UserID, sc.HouseholdID, s.Year, periods, s.ExclusiveUse, s.NotPassage, s.SameWork, s.Mittelpunkt, s.SharedPct,
		costs, overrides)
	return err
}

// Delete removes the caller's setup of a year; it reports whether there was one.
func (Store) Delete(ctx context.Context, tx pgx.Tx, year int) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM tax_arbeitszimmer WHERE owner_id = lh_user_id() AND year = $1`, year)
	return tag.RowsAffected() > 0, err
}
