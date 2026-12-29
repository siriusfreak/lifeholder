package server

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/tax"
	healthport "github.com/siriusfreak/lifeholder/packs/de/health/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// taxBonus is tax.BonusSource over health/port.BonusPayouts: the caller's own Krankenkasse bonus
// payouts of a year (health data is private; the call runs in the caller's scope).
type taxBonus struct{ payouts healthport.BonusPayouts }

func (a taxBonus) BonusPayouts(ctx context.Context, s scope.Scope, paidYear int) ([]tax.BonusPayout, error) {
	ps, err := a.payouts.BonusPayouts(ctx, s, paidYear)
	if err != nil {
		return nil, err
	}
	out := make([]tax.BonusPayout, 0, len(ps))
	for _, p := range ps {
		out = append(out, tax.BonusPayout{ProgrammeYear: p.ProgrammeYear, Amount: p.Amount, PaidOn: p.PaidOn,
			TransactionIDs: p.TransactionIDs, Manual: p.Manual})
	}
	return out, nil
}

var _ tax.BonusSource = taxBonus{}
