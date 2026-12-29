package subscriptions

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.Planner = (*Service)(nil)

// PlannedSubscriptions implements port.Planner: the active subscriptions visible to the caller.
func (s *Service) PlannedSubscriptions(ctx context.Context, sc scope.Scope) ([]port.PlannedSubscription, error) {
	subs, err := s.List(ctx, sc, ListFilter{Status: StatusActive})
	if err != nil {
		return nil, err
	}
	out := make([]port.PlannedSubscription, 0, len(subs))
	for _, x := range subs {
		if x.MergedInto != nil {
			continue
		}
		name := x.Display
		if name == "" {
			name = viaName(x)
		}
		p := port.PlannedSubscription{ID: x.ID, OwnerID: x.OwnerID, Name: name, Category: string(x.Category),
			Cadence: string(x.Cadence), Amount: x.Amount, Currency: x.Currency, Variable: x.Variable, AccountID: x.AccountID,
			LastCharge: x.LastCharge, NextCharge: x.NextCharge, Visibility: x.Visibility}
		if x.CancelledOn != nil && x.TermEnd != nil {
			p.TermEnd = x.TermEnd
		}
		out = append(out, p)
	}
	return out, nil
}
