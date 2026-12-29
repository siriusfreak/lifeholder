package search

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/puddle/v2"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// chunks.tsv has one of two shapes (migration 20270204070100_search_chunks_tsv.sql, ADR 0009 §5):
// a plain column a trigger keeps (the trigger path, the default since the wave-1 rehearsal) or a
// generated column (the rewrite path, for an installation that chose the table rewrite). Search
// reads and writes chunks the same way on both. On the plain column a passage may lack its vector
// (the migration keeps every stored one, so normally none does); the backfill below fills those,
// and lexical search misses them until it has.

// TSVBackfillBatch is how many passages one transaction of the backfill fills.
const TSVBackfillBatch = 500

// tsvIsPlain reports whether chunks.tsv is the trigger path's plain column.
func tsvIsPlain(ctx context.Context, db SystemDB) (bool, error) {
	var generated string
	err := db.AsSystem(ctx, "search: shape of chunks.tsv", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT attgenerated::text FROM pg_attribute
			WHERE attrelid = 'public.chunks'::regclass AND attname = 'tsv' AND NOT attisdropped`).Scan(&generated)
	})
	return err == nil && generated == "", err
}

// BackfillTSV fills chunks.tsv where it is NULL, member by member in the member's own scope (RLS
// lets a member update their own passages only), batch passages per transaction: a stop loses at
// most one batch and the next run continues where this one ended (ADR 0011 §2). It returns how
// many passages it filled. On the generated column it does nothing.
func BackfillTSV(ctx context.Context, db ModuleDB, batch int) (int, error) {
	if batch <= 0 {
		batch = TSVBackfillBatch
	}
	plain, err := tsvIsPlain(ctx, db)
	if err != nil || !plain {
		return 0, err
	}
	var members []scope.Scope
	if err := db.AsSystem(ctx, "search: chunks.tsv backfill per member", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, household_id FROM users ORDER BY id`)
		if err != nil {
			return err
		}
		members, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (scope.Scope, error) {
			var s scope.Scope
			err := r.Scan(&s.UserID, &s.HouseholdID)
			return s, err
		})
		return err
	}); err != nil {
		return 0, err
	}
	total := 0
	for _, m := range members {
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			var n int64
			if err := db.InScope(ctx, m, func(tx pgx.Tx) error {
				// The trigger computes tsv on this update too; the expression is its own, so either
				// way the passage gets the vector a fresh insert would.
				tag, err := tx.Exec(ctx, `WITH todo AS (
						SELECT id FROM chunks WHERE owner_id = lh_user_id() AND tsv IS NULL
						ORDER BY id LIMIT $1 FOR UPDATE SKIP LOCKED)
					UPDATE chunks c SET tsv = search_chunks_tsv(c.lang, c.header, c.content)
					FROM todo WHERE c.id = todo.id`, batch)
				n = tag.RowsAffected()
				return err
			}); err != nil {
				return total, err
			}
			total += int(n)
			if n < int64(batch) {
				break
			}
		}
	}
	return total, nil
}

// startBackfill runs BackfillTSV in the background on the plain column, logging what it did. The
// check of the column's shape is the only query on the generated column.
func (m *Module) startBackfill(ctx context.Context) {
	plain, err := tsvIsPlain(ctx, m.deps.DB)
	if err != nil {
		m.logger.WarnContext(ctx, "search: could not read the shape of chunks.tsv; no backfill this start", "error", err)
		return
	}
	if !plain {
		return
	}
	go func() {
		start := time.Now()
		n, err := BackfillTSV(ctx, m.deps.DB, TSVBackfillBatch)
		attrs := []any{"filled", n, "duration_ms", time.Since(start).Milliseconds()}
		switch {
		case err != nil && stopping(ctx, err):
			// A process that ends right after its start (a migration-only boot, seed-demo, a
			// stop during the first seconds) closes the pools under the backfill: nothing is lost.
			m.logger.InfoContext(ctx, "search: chunks.tsv backfill interrupted by the stop; the next start continues", attrs...)
		case err != nil:
			m.logger.ErrorContext(ctx, "search: chunks.tsv backfill stopped; the next start continues", append(attrs, "error", err)...)
		case n > 0:
			m.logger.InfoContext(ctx, "search: chunks.tsv backfilled", attrs...)
		}
	}()
}

// stopping reports whether err is the process stopping under the backfill: its context ended or
// the pools were closed.
func stopping(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, puddle.ErrClosedPool)
}
