package networth

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	nwport "github.com/siriusfreak/lifeholder/internal/networth/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ nwport.Plans = (*Service)(nil)

// Instalments implements networth/port.Plans.
func (s *Service) Instalments(ctx context.Context, sc scope.Scope, from, to time.Time) ([]nwport.Instalment, error) {
	from, to = day(from), day(to)
	var ls []Liability
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ls, err = listLiabilities(ctx, tx)
		return err
	}); err != nil || len(ls) == 0 {
		return nil, err
	}
	start, err := s.historyStart(ctx, sc)
	if err != nil {
		return nil, err
	}
	bookings, err := s.src.Bookings.Bookings(ctx, sc, finport.BookingFilter{Since: day(start)})
	if err != nil {
		return nil, err
	}
	pm := map[uuid.UUID]Plan{}
	for _, l := range ls {
		pm[l.ID] = BuildPlan(l)
	}
	pays := MatchPayments(ls, pm, bookings, day(start))
	var out []nwport.Instalment
	for _, l := range ls {
		if l.ClosedOn != nil && !l.ClosedOn.After(from) {
			continue
		}
		p := pays[l.ID]
		for i, r := range pm[l.ID].Rows {
			if r.Due.Before(from) || r.Due.After(to) {
				continue
			}
			out = append(out, nwport.Instalment{LiabilityID: l.ID, OwnerID: l.OwnerID, Shared: l.Shared, Name: l.Name,
				Creditor: l.Creditor, Due: r.Due, Amount: r.Payment, CoveredBy: l.AccountID,
				Paid: !p.BySchedule && i < p.Before+len(p.Dates)})
		}
	}
	return out, nil
}

// SavingsDates implements networth/port.Plans.
func (s *Service) SavingsDates(ctx context.Context, sc scope.Scope, from, to time.Time) ([]nwport.SavingsDate, error) {
	from, to = day(from), day(to)
	var ts []SavingsTerm
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		ts, err = listTerms(ctx, tx)
		return err
	}); err != nil || len(ts) == 0 {
		return nil, err
	}
	accounts, err := s.src.Finance.AccountBalances(ctx, sc)
	if err != nil {
		return nil, err
	}
	ts = currentTerms(ts, accounts)
	var out []nwport.SavingsDate
	in := func(d *time.Time) bool { return d != nil && !d.Before(from) && !d.After(to) }
	for _, t := range ts {
		if in(t.PromoUntil) {
			out = append(out, nwport.SavingsDate{AccountID: t.AccountID, OwnerID: t.OwnerID, Shared: t.Shared, Kind: "promo_end",
				On: *t.PromoUntil, Rate: t.Rate, FollowRate: t.FollowRate})
		}
		if in(t.MaturesOn) {
			out = append(out, nwport.SavingsDate{AccountID: t.AccountID, OwnerID: t.OwnerID, Shared: t.Shared, Kind: "maturity",
				On: *t.MaturesOn, Rate: t.Rate})
		}
	}
	return out, nil
}
