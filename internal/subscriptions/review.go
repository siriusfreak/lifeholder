package subscriptions

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.Reviewer = (*Service)(nil)

// ReviewSubscriptions implements port.Reviewer: the visible subscriptions (ignored ones and merged
// duplicates aside) with their price changes in [from, to] (a promo's agreed step is no rise). RLS decides what is visible: a
// member's private subscription and its findings never reach the other member.
func (s *Service) ReviewSubscriptions(ctx context.Context, sc scope.Scope, from, to time.Time) ([]port.ReviewSubscription, error) {
	subs, err := s.List(ctx, sc, ListFilter{})
	if err != nil {
		return nil, err
	}
	changes := map[uuid.UUID][]port.PriceChange{}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT subscription_id, on_date, old_amount::text, new_amount::text
			FROM subscription_events
			WHERE kind = 'price_changed' AND source <> 'promo' AND on_date BETWEEN $1 AND $2
			  AND old_amount IS NOT NULL AND new_amount IS NOT NULL
			ORDER BY on_date, id`, from, to)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var c port.PriceChange
			var oldA, newA string
			if err := rows.Scan(&id, &c.On, &oldA, &newA); err != nil {
				return err
			}
			if c.Old, err = decimal.NewFromString(oldA); err != nil {
				return err
			}
			if c.New, err = decimal.NewFromString(newA); err != nil {
				return err
			}
			changes[id] = append(changes[id], c)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]port.ReviewSubscription, 0, len(subs))
	for _, x := range subs {
		if x.MergedInto != nil || x.Status == StatusIgnored {
			continue
		}
		name := x.Display
		if name == "" {
			name = viaName(x)
		}
		out = append(out, port.ReviewSubscription{ID: x.ID, OwnerID: x.OwnerID, Name: name, Category: string(x.Category),
			Cadence: string(x.Cadence), Status: string(x.Status), Amount: x.Amount.Abs(), Currency: x.Currency,
			Variable: x.Variable, FirstCharge: x.FirstCharge, CancelledOn: x.CancelledOn, PriceChanges: changes[x.ID],
			Visibility: x.Visibility})
	}
	return out, nil
}
