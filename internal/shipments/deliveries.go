package shipments

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.Deliveries = (*Service)(nil)

// DeliveredAt implements port.Deliveries over the caller's own orders and their delivered parcels.
func (s *Service) DeliveredAt(ctx context.Context, sc scope.Scope, orderRefs []string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	byKey := map[string][]string{}
	var keys []string
	for _, r := range orderRefs {
		k := alnum(r) // upper case, letters and digits only (any length, unlike refKey)
		if k == "" {
			continue
		}
		if _, seen := byKey[k]; !seen {
			keys = append(keys, k)
		}
		byKey[k] = append(byKey[k], r)
	}
	if len(keys) == 0 {
		return out, nil
	}
	// The delivery day the owner set on the order (an order with no parcel, or one tracked wrong)
	// comes before the parcels' delivery.
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT upper(regexp_replace(o.order_ref, '[^[:alnum:]]', '', 'g')) AS k,
				max(o.delivered_on_manual), max(sh.delivered_at)
			FROM orders o LEFT JOIN shipments sh ON sh.order_id = o.id AND sh.status = 'delivered' AND sh.delivered_at IS NOT NULL
			WHERE o.owner_id = lh_user_id() AND (o.delivered_on_manual IS NOT NULL OR sh.delivered_at IS NOT NULL)
			  AND upper(regexp_replace(o.order_ref, '[^[:alnum:]]', '', 'g')) = ANY($1)
			GROUP BY 1`, keys)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var manual, parcel *time.Time
			if err := rows.Scan(&k, &manual, &parcel); err != nil {
				return err
			}
			at := parcel
			if manual != nil {
				v := time.Date(manual.Year(), manual.Month(), manual.Day(), 0, 0, 0, 0, time.UTC)
				at = &v
			}
			if at == nil {
				continue
			}
			for _, r := range byKey[k] {
				out[r] = *at
			}
		}
		return rows.Err()
	})
	return out, err
}
