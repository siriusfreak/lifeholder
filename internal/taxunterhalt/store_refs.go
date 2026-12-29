package taxunterhalt

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectRecipient is how a person the caller supports (Unterhalt) appears in refs and links (?open=tax_unterhalt_recipient:<id>).
const SubjectRecipient = "tax_unterhalt_recipient"

// resolveRefs is the refs of the ids the caller sees (tax_unterhalt_recipients, RLS): their title, the
// page that opens them, and who sees them.
func resolveRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, visibility, label FROM tax_unterhalt_recipients WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis, label string
		if err := rows.Scan(&r.ID, &vis, &label); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.Title, r.Name = SubjectRecipient, scope.Visibility(vis), label, label
		// A person is supported over years: the tax page opens them on the default one.
		r.URL = "/papers/tax?open=" + SubjectRecipient + ":" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}
