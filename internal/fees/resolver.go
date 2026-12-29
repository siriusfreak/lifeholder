package fees

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Resolver turns hint ids into links for the viewer (the source of a hint's to-do). RLS decides:
// another member's private hint resolves to nothing.
type Resolver struct{}

var _ prefs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectHint }

var hintTitle = map[string]string{HintFreeAccount: "Kontoführung", HintCardFee: "Kartengebühr", HintFXCard: "Fremdwährung",
	HintPayPalFX: "PayPal Fremdwährung", HintATM: "Geldautomat", HintPayment: "PayPal/Klarna", HintReturnDebit: "Rücklastschrift",
	HintDunning: "Mahngebühren", HintBroker: "Broker", HintPriceRise: "Preiserhöhung", HintPayYearly: "Ratenzuschlag"}

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]prefs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, code, account_label, visibility FROM fee_hints WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []prefs.Ref
	for rows.Next() {
		var r prefs.Ref
		var code, label, vis string
		if err := rows.Scan(&r.ID, &code, &label, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility, r.URL = SubjectHint, scope.Visibility(vis), "/fees"
		r.Title = hintTitle[code]
		if label != "" {
			r.Title += " · " + label
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
