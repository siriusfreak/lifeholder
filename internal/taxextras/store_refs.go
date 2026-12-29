package taxextras

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectStatement is how a Nebenkosten statement appears in refs and links (?open=tax_nebenkosten:<id>).
const SubjectStatement = "tax_nebenkosten"

// resolveRefs is the refs of the ids the caller sees (tax_nebenkosten, RLS): their title, the
// page that opens them, and who sees them.
func resolveRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, visibility, title, issued_on FROM tax_nebenkosten WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis, title string
		var issued *time.Time
		if err := rows.Scan(&r.ID, &vis, &title, &issued); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.Title, r.Name = SubjectStatement, scope.Visibility(vis), title, title
		r.URL = "/papers/tax?open=" + SubjectStatement + ":" + r.ID.String()
		if issued != nil {
			r.Date = issued.Format(time.DateOnly)
			r.URL = fmt.Sprintf("/papers/tax/%d/expenses/nebenkosten?open=%s:%s", issued.Year(), SubjectStatement, r.ID)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
