package db_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The LLM budget per household (20270203200000) on a database with the installation-wide daily
// spend of before: with one household the days become its own, with two they stay unattributed
// (household_id NULL); rolling back sums each day again.
func TestLLMUsagePerHousehold(t *testing.T) {
	ctx := context.Background()
	type row struct {
		hh  uuid.UUID
		day string
		usd float64
	}
	rows := func(t *testing.T, d *dbtest.DB) []row {
		t.Helper()
		var out []row
		err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			rs, err := tx.Query(ctx, `SELECT COALESCE(household_id, '00000000-0000-0000-0000-000000000000'), day::text, usd::float8
				FROM llm_usage ORDER BY day, household_id NULLS FIRST`)
			if err != nil {
				return err
			}
			defer rs.Close()
			for rs.Next() {
				var r row
				if err := rs.Scan(&r.hh, &r.day, &r.usd); err != nil {
					return err
				}
				out = append(out, r)
			}
			return rs.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := func(t *testing.T, households int) (*dbtest.DB, []uuid.UUID) {
		t.Helper()
		d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20270203180000")))
		var ids []uuid.UUID
		for range households {
			ids = append(ids, d.SeedHousehold(t).ID)
		}
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO llm_usage (day, usd) VALUES ('2026-12-01', 1.5), ('2026-12-02', 0.25)`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
			t.Fatal(err)
		}
		return d, ids
	}

	t.Run("one household", func(t *testing.T) {
		d, ids := before(t, 1)
		got := rows(t, d)
		if len(got) != 2 || got[0] != (row{ids[0], "2026-12-01", 1.5}) || got[1] != (row{ids[0], "2026-12-02", 0.25}) {
			t.Fatalf("rows = %+v", got)
		}
		// The backfill lifted the forced RLS of households only for itself.
		var forced bool
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = 'households'::regclass`).Scan(&forced)
		}); err != nil || !forced {
			t.Fatalf("households RLS forced = %v, %v", forced, err)
		}
	})

	t.Run("two households, then down", func(t *testing.T) {
		d, ids := before(t, 2)
		got := rows(t, d)
		if len(got) != 2 || got[0].hh != uuid.Nil || got[1].hh != uuid.Nil {
			t.Fatalf("rows = %+v", got)
		}
		// Spend of both households on one day, and the unattributed row of the same day.
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO llm_usage (household_id, day, usd) VALUES ($1, '2026-12-01', 2), ($2, '2026-12-01', 0.5)`,
				ids[0], ids[1])
			return err
		}); err != nil {
			t.Fatal(err)
		}
		cfg, err := pgx.ParseConfig(d.OwnerDSN)
		if err != nil {
			t.Fatal(err)
		}
		sqlDB := stdlib.OpenDB(*cfg)
		defer sqlDB.Close()
		p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, preContract(t), goose.WithAllowOutofOrder(true),
			goose.WithDisableGlobalRegistry(true))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.DownTo(ctx, 20270203180000); err != nil {
			t.Fatalf("down: %v", err)
		}
		var days []string
		var sums []float64
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			rs, err := tx.Query(ctx, `SELECT day::text, usd::float8 FROM llm_usage ORDER BY day`)
			if err != nil {
				return err
			}
			defer rs.Close()
			for rs.Next() {
				var day string
				var usd float64
				if err := rs.Scan(&day, &usd); err != nil {
					return err
				}
				days, sums = append(days, day), append(sums, usd)
			}
			return rs.Err()
		}); err != nil {
			t.Fatal(err)
		}
		if len(days) != 2 || days[0] != "2026-12-01" || sums[0] != 4 || sums[1] != 0.25 {
			t.Fatalf("after down: %v %v", days, sums)
		}
		if _, err := p.Up(ctx); err != nil {
			t.Fatalf("up again: %v", err)
		}
	})
}
