package vocab

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// Orphan is a stored key that no enabled unit registers (ADR 0002 §3, "vocabulary orphans"): the
// rows of a removed plugin or pack, or a write path's bug of the right shape. The rows stay
// readable; the UI shows the value as unavailable.
type Orphan struct {
	Set    string
	Column Column
	Key    string
	Rows   int64
}

// Stored counts the values of a set's columns as tx sees them (a member's scope: the household's
// rows and the member's own private ones), per column and value. NULL is not a value.
func Stored(ctx context.Context, tx pgx.Tx, s Set) (map[Column]map[string]int64, error) {
	out := map[Column]map[string]int64{}
	for _, c := range s.Columns {
		// Identifiers come from the module's declaration (checked by New), never from input. An array
		// column counts the rows holding each key.
		col, table := pgx.Identifier{c.Column}.Sanitize(), pgx.Identifier{c.Table}.Sanitize()
		q := fmt.Sprintf(`SELECT %s, count(*) FROM %s WHERE %s IS NOT NULL GROUP BY 1`, col, table, col)
		if c.Array {
			q = fmt.Sprintf(`SELECT u.v, count(*) FROM %s t, LATERAL (SELECT DISTINCT x AS v FROM unnest(t.%s) x) u
				WHERE u.v IS NOT NULL GROUP BY 1`, table, col)
		}
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return nil, fmt.Errorf("vocab: read %s: %w", c, err)
		}
		counts := map[string]int64{}
		for rows.Next() {
			var k string
			var n int64
			if err := rows.Scan(&k, &n); err != nil {
				rows.Close()
				return nil, fmt.Errorf("vocab: read %s: %w", c, err)
			}
			counts[k] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("vocab: read %s: %w", c, err)
		}
		out[c] = counts
	}
	return out, nil
}

// Orphans lists, for every set, the stored values tx sees that the registry does not know, sorted by
// set, column and key.
func (r *Registry) Orphans(ctx context.Context, tx pgx.Tx) ([]Orphan, error) {
	var out []Orphan
	for _, s := range r.Sets() {
		stored, err := Stored(ctx, tx, s)
		if err != nil {
			return nil, err
		}
		out = append(out, r.orphansOf(s, stored)...)
	}
	return out, nil
}

// orphansOf is Orphans for one set's counts.
func (r *Registry) orphansOf(s Set, stored map[Column]map[string]int64) []Orphan {
	var out []Orphan
	for _, c := range s.Columns {
		for k, n := range stored[c] {
			if !r.Known(s.Name, k) {
				out = append(out, Orphan{Set: s.Name, Column: c, Key: k, Rows: n})
			}
		}
	}
	slices.SortFunc(out, func(a, b Orphan) int {
		return cmp.Or(cmp.Compare(a.Set, b.Set), cmp.Compare(a.Column.String(), b.Column.String()), cmp.Compare(a.Key, b.Key))
	})
	return out
}
