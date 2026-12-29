package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const changeColumns = `id, table_name, row_id, op, changes, actor_kind, actor_id, run_id, COALESCE(run_label, ''), at`

func scanChange(row pgx.Row) (Change, error) {
	var c Change
	var op string
	var raw []byte
	if err := row.Scan(&c.ID, &c.Table, &c.RowID, &op, &raw, &c.ActorKind, &c.ActorID, &c.RunID, &c.RunLabel, &c.At); err != nil {
		return Change{}, err
	}
	c.Op = Op(op)
	fields, err := decodeFields(raw)
	if err != nil {
		return Change{}, err
	}
	c.Fields = fields
	return c, nil
}

// decodeFields turns {"col": [old, new]} into fields sorted by column.
func decodeFields(raw []byte) ([]Field, error) {
	if len(raw) == 0 {
		return []Field{}, nil
	}
	var m map[string][2]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("history: decode changes: %w", err)
	}
	out := make([]Field, 0, len(m))
	for col, v := range m {
		out = append(out, Field{Column: col, Old: v[0], New: v[1]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Column < out[j].Column })
	return out, nil
}

func queryChanges(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]Change, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		c, err := scanChange(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func recordChanges(ctx context.Context, tx pgx.Tx, table string, id uuid.UUID, limit int) ([]Change, error) {
	return queryChanges(ctx, tx, `SELECT `+changeColumns+` FROM entity_changes
		WHERE table_name = $1 AND row_id = $2 ORDER BY id DESC LIMIT $3`, table, id, limit)
}

func runChanges(ctx context.Context, tx pgx.Tx, run uuid.UUID, limit int) ([]Change, error) {
	return queryChanges(ctx, tx, `SELECT `+changeColumns+` FROM entity_changes
		WHERE run_id = $1 ORDER BY id LIMIT $2`, run, limit)
}

// runSummary groups by run among the rows RLS shows. The household filter repeats the policy so
// the recent-runs index applies.
const runSummary = `SELECT run_id,
       (array_agg(actor_kind ORDER BY id))[1], (array_agg(actor_id ORDER BY id))[1], COALESCE(max(run_label), ''),
       min(at), max(at), count(DISTINCT table_name || ':' || row_id::text),
       count(*) FILTER (WHERE op = 'update'), count(*) FILTER (WHERE op = 'insert'), count(*) FILTER (WHERE op = 'delete'),
       array_agg(DISTINCT table_name ORDER BY table_name)
  FROM entity_changes`

func scanRuns(rows pgx.Rows) ([]Run, error) {
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.RunID, &r.ActorKind, &r.ActorID, &r.Label, &r.StartedAt, &r.EndedAt, &r.Rows,
			&r.Updates, &r.Inserts, &r.Deletes, &r.Tables); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func listRuns(ctx context.Context, tx pgx.Tx, f RunFilter, now time.Time) ([]Run, error) {
	since := now.Add(-time.Duration(f.Days) * 24 * time.Hour)
	rows, err := tx.Query(ctx, runSummary+`
		WHERE household_id = lh_household_id() AND run_id IS NOT NULL AND at >= $1 AND ($2 = '' OR actor_kind = $2)
		GROUP BY run_id ORDER BY max(id) DESC LIMIT $3`, since, f.Actor, f.Limit)
	if err != nil {
		return nil, err
	}
	return scanRuns(rows)
}

func getRun(ctx context.Context, tx pgx.Tx, run uuid.UUID) (Run, error) {
	rows, err := tx.Query(ctx, runSummary+` WHERE run_id = $1 GROUP BY run_id`, run)
	if err != nil {
		return Run{}, err
	}
	runs, err := scanRuns(rows)
	if err != nil {
		return Run{}, err
	}
	if len(runs) == 0 {
		return Run{}, ErrNotFound
	}
	return runs[0], nil
}

// prune deletes the caller's own history rows older than cutoff, at most batches × batch rows.
func prune(ctx context.Context, tx pgx.Tx, cutoff time.Time, batch, batches int) (int, error) {
	total := 0
	for range batches {
		tag, err := tx.Exec(ctx, `DELETE FROM entity_changes WHERE id IN (
			SELECT id FROM entity_changes WHERE owner_id = lh_user_id() AND at < $1 ORDER BY at LIMIT $2)`,
			cutoff, batch)
		if err != nil {
			return total, err
		}
		n := int(tag.RowsAffected())
		total += n
		if n < batch {
			break
		}
	}
	return total, nil
}

var errDryRun = errors.New("history: dry run")
