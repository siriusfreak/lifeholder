package health

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/packs/de/health/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BonusPayouts implements port.BonusPayouts.
func (s *Service) BonusPayouts(ctx context.Context, sc scope.Scope, paidYear int) ([]port.BonusPayout, error) {
	if paidYear < 2000 || paidYear > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	var out []port.BonusPayout
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		ys, err := listPaidYears(ctx, tx, paidYear)
		for _, y := range ys {
			out = append(out, port.BonusPayout{ProgrammeYear: y.Year, Amount: *y.PayoutAmount, PaidOn: *y.PaidOn,
				TransactionIDs: y.PayoutTxIDs, Manual: y.PayoutManual})
		}
		return err
	})
	return out, err
}

var _ port.BonusPayouts = (*Service)(nil)
