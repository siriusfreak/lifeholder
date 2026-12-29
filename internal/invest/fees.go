package invest

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.FeeReader = (*Service)(nil)

// BrokerFees implements port.FeeReader for the fee audit: the commission of every trade (fee_eur)
// and every separate fee event (its cash effect plus any fee on it), in EUR.
func (s *Service) BrokerFees(ctx context.Context, sc scope.Scope, from, to time.Time) ([]port.BrokerFee, error) {
	var out []port.BrokerFee
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.account_id, e.owner_id, e.visibility = 'household', a.broker, a.label,
				e.trade_date, e.kind,
				(CASE WHEN e.kind = 'fee' THEN -LEAST(e.amount_eur, 0) ELSE 0 END + e.fee_eur)::text, e.description
			FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
			WHERE (e.fee_eur > 0 OR (e.kind = 'fee' AND e.amount_eur < 0)) AND e.trade_date BETWEEN $1 AND $2
			ORDER BY e.trade_date, e.id`, from, to)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.BrokerFee, error) {
			var f port.BrokerFee
			var amount string
			if err := r.Scan(&f.ID, &f.AccountID, &f.OwnerID, &f.Shared, &f.Broker, &f.AccountLabel, &f.Date, &f.Kind, &amount,
				&f.Description); err != nil {
				return f, err
			}
			var err error
			f.Amount, err = decimal.NewFromString(amount)
			return f, err
		})
		return err
	})
	return out, err
}
