package llm_test

import (
	"context"
	"math"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

func TestPGSpend(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	s := llm.NewPGSpend(d)
	ctx := context.Background()
	hh := h.A.HouseholdID
	if got, err := s.Spent(ctx, hh, "2026-11-20"); err != nil || got != 0 {
		t.Fatalf("empty day = %v, %v", got, err)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := s.Add(ctx, hh, "2026-11-20", 0.25); err != nil {
				t.Error(err)
			}
			// Calls without a scope: one row too, not one per add (NULLs are equal in the key).
			if _, err := s.Add(ctx, uuid.Nil, "2026-11-20", 0.5); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, err := s.Spent(ctx, hh, "2026-11-20"); err != nil || math.Abs(got-2.5) > 1e-9 {
		t.Fatalf("after concurrent adds = %v, %v", got, err)
	}
	if got, err := s.Spent(ctx, uuid.Nil, "2026-11-20"); err != nil || math.Abs(got-5) > 1e-9 {
		t.Fatalf("unscoped = %v, %v", got, err)
	}
	if got, _ := s.Spent(ctx, other.A.HouseholdID, "2026-11-20"); got != 0 {
		t.Fatalf("another household = %v", got)
	}
	if got, _ := s.Spent(ctx, hh, "2026-11-21"); got != 0 {
		t.Fatalf("other day = %v", got)
	}
	var rows int
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM llm_usage`).Scan(&rows)
	}); err != nil || rows != 2 {
		t.Fatalf("rows = %d, %v", rows, err)
	}
}
