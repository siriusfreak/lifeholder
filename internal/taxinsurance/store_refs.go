package taxinsurance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectInsurance is how an insurance policy appears in refs and links (?open=tax_insurance:<id>).
const SubjectInsurance = "tax_insurance"

// resolveRefs is the refs of the ids the caller sees (tax_insurances, RLS): their title, the
// page that opens them, and who sees them.
func resolveRefs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, visibility, name, insurer FROM tax_insurances WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var vis, name, insurer string
		if err := rows.Scan(&r.ID, &vis, &name, &insurer); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.Title, r.Name = SubjectInsurance, scope.Visibility(vis), name, name
		if insurer != "" && insurer != name {
			r.Title = name + " · " + insurer
		}
		// A policy runs over years: the tax page opens it on the default one.
		r.URL = "/papers/tax?open=" + SubjectInsurance + ":" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}
