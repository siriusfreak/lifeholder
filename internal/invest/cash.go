package invest

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.CashMovementReader = (*Service)(nil)

// CashMovements implements port.CashMovementReader for finance: the deposits and withdrawals of
// every broker account visible in sc since a date (zero: all), oldest first.
func (s *Service) CashMovements(ctx context.Context, sc scope.Scope, since time.Time) ([]port.CashMovement, error) {
	var from any
	if !since.IsZero() {
		from = since
	}
	var out []port.CashMovement
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT e.id, e.account_id, e.owner_id, e.visibility = 'household', a.broker, a.label, a.account_ref,
				e.trade_date, e.amount::text, e.currency, e.description
			FROM broker_events e JOIN broker_accounts a ON a.id = e.account_id
			WHERE e.kind IN ('deposit', 'withdrawal') AND ($1::date IS NULL OR e.trade_date >= $1)
			ORDER BY e.trade_date, e.id`, from)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.CashMovement, error) {
			var m port.CashMovement
			var amount string
			if err := r.Scan(&m.ID, &m.AccountID, &m.OwnerID, &m.Shared, &m.Broker, &m.AccountLabel, &m.AccountRef, &m.Date, &amount,
				&m.Currency, &m.Description); err != nil {
				return m, err
			}
			var err error
			m.Amount, err = decimal.NewFromString(amount)
			return m, err
		})
		return err
	})
	return out, err
}
