package taxpurchases

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectLine is how a line of the purchase register appears in refs and links (?open=tax_purchase_line:<id>).
const SubjectLine = "tax_purchase_line"

// resolveRefs is the refs of the ids the caller sees (tax_purchase_lines, RLS): their title, the
// page that opens them, and who sees them.
func resolveRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT l.id, l.visibility, p.year, p.merchant, l.description, p.paid_on
		FROM tax_purchase_lines l JOIN tax_purchases p ON p.id = l.purchase_id WHERE l.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis, merchant, desc string
		var year int
		var paid time.Time
		if err := rows.Scan(&r.ID, &vis, &year, &merchant, &desc, &paid); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.Title, r.Name = SubjectLine, scope.Visibility(vis), merchant+": "+desc, merchant
		r.Date = paid.Format(time.DateOnly)
		r.URL = fmt.Sprintf("/papers/tax/%d/expenses/purchases?open=%s:%s", year, SubjectLine, r.ID)
		out = append(out, r)
	}
	return out, rows.Err()
}
