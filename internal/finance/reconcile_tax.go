package finance

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// bookingStateReader implements port.BookingStates for the tax module's filed guard (§9.56).
type bookingStateReader struct{ db DB }

var _ port.BookingStates = bookingStateReader{}

// BookingStates is what main hands to the tax module's filed guard (port.BookingStates).
func (m *Module) BookingStates() port.BookingStates { return bookingStateReader{db: m.deps.DB} }

// BookingStates implements port.BookingStates.
func (r bookingStateReader) BookingStates(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]port.BookingState, error) {
	var out []port.BookingState
	if len(ids) == 0 {
		return out, nil
	}
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.visibility = 'household' AND t.hidden_by IS NULL, t.booking_date,
				t.amount::text, t.currency,
				t.account_id::text, COALESCE(t.category_key, ''), COALESCE(t.tax_tag, ''),
				COALESCE(NULLIF(t.merchant_name, ''), NULLIF(t.display_name, ''), t.counterparty),
				COALESCE((SELECT string_agg(p.category_key || ':' || p.amount::text || ':' || COALESCE(p.tax_tag, ''), '|' ORDER BY p.position)
					FROM finance_tx_split_parts p WHERE p.tx_id = t.id), '')
			FROM transactions t WHERE t.id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s port.BookingState
			var day time.Time
			var amount, currency, account, cat, tag, name, split string
			if err := rows.Scan(&s.ID, &s.OwnerID, &s.Shared, &day, &amount, &currency, &account, &cat, &tag, &name, &split); err != nil {
				return err
			}
			s.Fields = map[string]string{"date": day.Format(time.DateOnly), "amount": amount, "currency": currency,
				"account": account, "category": cat, "tax_tag": tag, "split": split}
			s.Label = strings.TrimSpace(day.Format("02.01.2006") + " " + truncate(name, 60) + " " + amount + " " + currency)
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}
