package finance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PaymentCategoryReader implements port.PaymentCategories over evidence_links (mail_extraction or
// document → transaction, role payment) and the booking's category, under RLS: a private link or
// booking of the other member is invisible, so it says nothing.
type PaymentCategoryReader struct{ db DB }

// NewPaymentCategoryReader returns the reader.
func NewPaymentCategoryReader(db DB) PaymentCategoryReader { return PaymentCategoryReader{db: db} }

var _ port.PaymentCategories = PaymentCategoryReader{}

// PaymentCategories implements port.PaymentCategories. A receipt paid by several bookings takes
// the caller's own earliest categorised one; transfers carry no spending category and are skipped.
func (r PaymentCategoryReader) PaymentCategories(ctx context.Context, sc scope.Scope, sourceIDs []uuid.UUID) (map[uuid.UUID]string, error) {
	out := map[uuid.UUID]string{}
	if len(sourceIDs) == 0 {
		return out, nil
	}
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT l.from_id, t.category_key
			FROM evidence_links l JOIN transactions t ON t.id = l.to_id
			WHERE l.from_kind IN ('mail_extraction', 'document') AND l.to_kind = 'transaction' AND l.role = 'payment'
			  AND l.from_id = ANY($1) AND COALESCE(t.category_key, '') <> '' AND NOT t.is_transfer
			ORDER BY l.from_id, (t.owner_id = lh_user_id()) DESC, t.booking_date, t.id`, sourceIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var cat string
			if err := rows.Scan(&id, &cat); err != nil {
				return err
			}
			if _, seen := out[id]; !seen {
				out[id] = cat
			}
		}
		return rows.Err()
	})
	return out, err
}
