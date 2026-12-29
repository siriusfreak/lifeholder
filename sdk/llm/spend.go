package llm

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SystemDB is the part of db.DB the spend store needs. The daily budget is platform bookkeeping
// per household (no owner, no content), so it lives on the system path.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// PGSpend is the SpendStore over table llm_usage(household_id, day, usd): one row per household
// and day, household_id NULL for calls made without a scope.
type PGSpend struct{ db SystemDB }

// NewPGSpend builds the store.
func NewPGSpend(db SystemDB) *PGSpend { return &PGSpend{db: db} }

var _ SpendStore = (*PGSpend)(nil)

// Spent implements SpendStore; an unknown day has spent nothing.
func (s *PGSpend) Spent(ctx context.Context, household uuid.UUID, day string) (float64, error) {
	var usd float64
	err := s.db.AsSystem(ctx, "llm: load daily budget", func(tx pgx.Tx) error {
		if household == uuid.Nil {
			return tx.QueryRow(ctx, `SELECT usd::float8 FROM llm_usage WHERE household_id IS NULL AND day = $1::date`, day).Scan(&usd)
		}
		return tx.QueryRow(ctx, `SELECT usd::float8 FROM llm_usage WHERE household_id = $1 AND day = $2::date`,
			household, day).Scan(&usd)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("llm: load spend: %w", err)
	}
	return usd, nil
}

// Add implements SpendStore with one upsert, so concurrent workers and replicas never lose an
// increment (the unique key treats NULL households as equal, so the scope-less bucket is one row).
func (s *PGSpend) Add(ctx context.Context, household uuid.UUID, day string, usd float64) (float64, error) {
	var hh *uuid.UUID
	if household != uuid.Nil {
		hh = &household
	}
	var total float64
	err := s.db.AsSystem(ctx, "llm: record daily spend", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO llm_usage (household_id, day, usd) VALUES ($1, $2::date, $3)
			ON CONFLICT ON CONSTRAINT llm_usage_household_day_key
			DO UPDATE SET usd = llm_usage.usd + EXCLUDED.usd, updated_at = now()
			RETURNING usd::float8`, hh, day, usd).Scan(&total)
	})
	if err != nil {
		return 0, fmt.Errorf("llm: record spend: %w", err)
	}
	return total, nil
}
