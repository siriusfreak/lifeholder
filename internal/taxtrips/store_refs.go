package taxtrips

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectTrip is how a trip of the trips register appears in refs and links (?open=tax_trip:<id>).
const SubjectTrip = "tax_trip"

// resolveRefs is the refs of the ids the caller sees (tax_trips, RLS): their title, the
// page that opens them, and who sees them.
func resolveRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, visibility, year, coalesce(nullif(destination, ''), nullif(title, ''), 'Trip'), start_on
		FROM tax_trips WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis, name string
		var year int
		var start time.Time
		if err := rows.Scan(&r.ID, &vis, &year, &name, &start); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.Title, r.Name = SubjectTrip, scope.Visibility(vis), name, name
		r.Date = start.Format(time.DateOnly)
		r.URL = fmt.Sprintf("/papers/tax/%d/expenses/trips?open=%s:%s", year, SubjectTrip, r.ID)
		out = append(out, r)
	}
	return out, rows.Err()
}
