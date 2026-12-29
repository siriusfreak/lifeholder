package tasks

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver turns task ids into links for the viewer (a case's timeline, §9.44); hidden ones are
// left out by RLS. The title carries the due day and a done mark.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectKind }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, title, status, due_on, visibility FROM tasks WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var title, status, vis string
		var due *time.Time
		if err := rows.Scan(&r.ID, &title, &status, &due, &vis); err != nil {
			return nil, err
		}
		parts := []string{}
		if status == "done" {
			parts = append(parts, "✓")
		}
		parts = append(parts, title)
		if due != nil {
			parts = append(parts, "· "+due.Format(time.DateOnly))
		}
		r.Kind, r.Visibility, r.URL = SubjectKind, scope.Visibility(vis), "/tasks?task="+r.ID.String()
		r.Title = strings.Join(parts, " ")
		out = append(out, r)
	}
	return out, rows.Err()
}
