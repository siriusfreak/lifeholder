package tax

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the häusliches Arbeitszimmer (§9.74), reached through
// ArbeitszimmerUseCases so the UseCases interface and its fakes stay as they are.

// ArbeitszimmerUseCases is what the endpoints need from Service.
type ArbeitszimmerUseCases interface {
	ArbeitszimmerStatus(ctx context.Context, sc scope.Scope, year int) (AZStatus, error)
	PutArbeitszimmer(ctx context.Context, sc scope.Scope, setup AZSetup) (AZStatus, error)
	DeleteArbeitszimmer(ctx context.Context, sc scope.Scope, year int) error
}

var _ ArbeitszimmerUseCases = (*Service)(nil)

func (o views) arbeitszimmer(ctx context.Context) (ArbeitszimmerUseCases, scope.Scope, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sc, err
	}
	uc, ok := o.uc.(ArbeitszimmerUseCases)
	if !ok {
		return nil, sc, ErrNotFound
	}
	return uc, sc, nil
}

// GetTaxArbeitszimmer serves the RPC ArbeitszimmerService.GetTaxArbeitszimmer
// (lifeholder.taxworkroom.v1).
func (o views) GetTaxArbeitszimmer(ctx context.Context, req api.GetTaxArbeitszimmerRequestObject) (api.ArbeitszimmerStatus, error) {
	uc, sc, err := o.arbeitszimmer(ctx)
	if err != nil {
		return api.ArbeitszimmerStatus{}, err
	}
	st, err := uc.ArbeitszimmerStatus(ctx, sc, int(req.Year))
	if err != nil {
		return api.ArbeitszimmerStatus{}, err
	}
	return azStatusToAPI(st), nil
}

// PutTaxArbeitszimmer serves the RPC ArbeitszimmerService.PutTaxArbeitszimmer
// (lifeholder.taxworkroom.v1).
func (o views) PutTaxArbeitszimmer(ctx context.Context, req api.PutTaxArbeitszimmerRequestObject) (api.ArbeitszimmerStatus, error) {
	uc, sc, err := o.arbeitszimmer(ctx)
	if err != nil {
		return api.ArbeitszimmerStatus{}, err
	}
	if req.Body == nil {
		return api.ArbeitszimmerStatus{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	setup, err := azSetupFromAPI(int(req.Year), *req.Body)
	if err != nil {
		return api.ArbeitszimmerStatus{}, err
	}
	st, err := uc.PutArbeitszimmer(ctx, sc, setup)
	if err != nil {
		return api.ArbeitszimmerStatus{}, err
	}
	return azStatusToAPI(st), nil
}

// DeleteTaxArbeitszimmer serves the RPC ArbeitszimmerService.DeleteTaxArbeitszimmer
// (lifeholder.taxworkroom.v1).
func (o views) DeleteTaxArbeitszimmer(ctx context.Context, req api.DeleteTaxArbeitszimmerRequestObject) error {
	uc, sc, err := o.arbeitszimmer(ctx)
	if err != nil {
		return err
	}
	if err := uc.DeleteArbeitszimmer(ctx, sc, int(req.Year)); err != nil {
		return err
	}
	return nil
}

func azDec(s string, field string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, fmt.Errorf("%w: %s", ErrInvalid, field)
	}
	return d, nil
}

func azSetupFromAPI(year int, b api.ArbeitszimmerSetup) (AZSetup, error) {
	s := AZSetup{Year: year, ExclusiveUse: b.ExclusiveUse, NotPassage: b.NotPassage, SameWork: b.SameWork,
		Mittelpunkt: string(b.Mittelpunkt), SharedPct: int(b.SharedPct), Periods: []AZPeriod{}, Costs: []AZCost{},
		Overrides: []AZOverride{}}
	for _, p := range b.Periods {
		room, err := azDec(p.RoomM2, "room_m2")
		if err != nil {
			return s, err
		}
		flat, err := azDec(p.FlatM2, "flat_m2")
		if err != nil {
			return s, err
		}
		per := AZPeriod{FromMonth: int(p.FromMonth), ToMonth: int(p.ToMonth), RoomM2: room, FlatM2: flat}
		if p.LeaseId != nil {
			id := uuid.UUID(*p.LeaseId)
			per.LeaseID = &id
		}
		if p.Label != nil {
			per.Label = *p.Label
		}
		s.Periods = append(s.Periods, per)
	}
	for _, c := range b.Costs {
		amt, err := azDec(c.Amount, "amount")
		if err != nil {
			return s, err
		}
		cost := AZCost{ID: c.Id, Kind: string(c.Kind), Description: c.Description, Amount: amt, Room: c.Room}
		if c.PaidOn != nil {
			t := c.PaidOn.Time
			cost.PaidOn = &t
		}
		s.Costs = append(s.Costs, cost)
	}
	for _, o := range b.Overrides {
		s.Overrides = append(s.Overrides, AZOverride{Key: o.Key, Include: o.Include})
	}
	return s, nil
}

func azSetupToAPI(s AZSetup) api.ArbeitszimmerSetup {
	out := api.ArbeitszimmerSetup{ExclusiveUse: s.ExclusiveUse, NotPassage: s.NotPassage, SameWork: s.SameWork,
		Mittelpunkt: api.ArbeitszimmerMittelpunkt(s.Mittelpunkt), SharedPct: int32(s.SharedPct),
		Periods: []api.ArbeitszimmerPeriod{}, Costs: []api.ArbeitszimmerCost{}, Overrides: []api.ArbeitszimmerOverride{}}
	for _, p := range s.Periods {
		out.Periods = append(out.Periods, azPeriodToAPI(p))
	}
	for _, c := range s.Costs {
		out.Costs = append(out.Costs, api.ArbeitszimmerCost{Id: c.ID, Kind: api.ArbeitszimmerCostKind(c.Kind),
			Description: c.Description, Amount: money(c.Amount), PaidOn: apiDate(c.PaidOn), Room: c.Room})
	}
	for _, o := range s.Overrides {
		out.Overrides = append(out.Overrides, api.ArbeitszimmerOverride{Key: o.Key, Include: o.Include})
	}
	return out
}

func azPeriodToAPI(p AZPeriod) api.ArbeitszimmerPeriod {
	out := api.ArbeitszimmerPeriod{FromMonth: int32(p.FromMonth), ToMonth: int32(p.ToMonth),
		RoomM2: p.RoomM2.StringFixed(2), FlatM2: p.FlatM2.StringFixed(2)}
	if p.LeaseID != nil {
		id := *p.LeaseID
		out.LeaseId = &id
	}
	if p.Label != "" {
		l := p.Label
		out.Label = &l
	}
	return out
}

func azStatusToAPI(st AZStatus) api.ArbeitszimmerStatus {
	e := st.Evaluation
	out := api.ArbeitszimmerStatus{Year: int32(st.Year), Ready: e.Ready, Blockers: []api.ArbeitszimmerStatusBlockers{},
		Months: []int32{}, AllHomeDays: int32(e.AllHomeDays), InMonthsDays: int32(e.InMonthsDays),
		Lines: []api.ArbeitszimmerLine{}, Actual: money(e.Actual), Pauschale: money(e.Pauschale),
		Variants: []api.ArbeitszimmerVariant{}, Chosen: api.ArbeitszimmerStatusChosen(e.Chosen.Key),
		EffectEur: money(st.Effect), PotentialEur: money(st.Potential), LumpSum: st.LumpSum,
		Leases: []api.ArbeitszimmerLease{}, Suggested: []api.ArbeitszimmerPeriod{}, SourcesFailed: []string{},
		Jahrespauschale: money(e.Params.Jahrespauschale.Value), TagesPerDay: money(e.Params.TagesPerDay.Value),
		TagesMaxDays: int32(e.Params.TagesMaxDays.Value.IntPart()), Kz: e.Params.Kz, KzVerified: e.Params.KzVerified,
		Evidence: api.ArbeitszimmerEvidenceDays{Known: e.EvidenceKnown, Supports: e.EvidenceSupports,
			HomeDays: int32(e.HomeDays), OfficeDays: int32(e.OfficeDays), TripDays: int32(e.TripDays),
			HomeShare: e.HomeShare.StringFixed(4)}}
	if e.Setup != nil {
		s := azSetupToAPI(*e.Setup)
		out.Setup = &s
	}
	for _, b := range e.Blockers {
		out.Blockers = append(out.Blockers, api.ArbeitszimmerStatusBlockers(b))
	}
	for m, q := range e.Months {
		if q {
			out.Months = append(out.Months, int32(m+1))
		}
	}
	for _, l := range e.Lines {
		al := api.ArbeitszimmerLine{Key: l.Key, Source: api.ArbeitszimmerLineSource(l.Source),
			Kind: api.ArbeitszimmerCostKind(l.Kind), Date: apiDate(l.Date), Description: l.Description,
			Amount: money(l.Amount), Share: l.Share.StringFixed(2), Room: l.Room, Shared: l.Shared, Default: l.Default,
			Include: l.Include, Overridden: l.Overridden, Period: int32(l.Period), Deductible: money(l.Deductible),
			Evidence: []api.ArbeitszimmerEvidence{}}
		if l.SourceID != uuid.Nil {
			id := l.SourceID
			al.SourceId = &id
		}
		if l.Reason != "" {
			r := api.ArbeitszimmerLineReason(l.Reason)
			al.Reason = &r
		}
		for _, ev := range l.Evidence {
			al.Evidence = append(al.Evidence, api.ArbeitszimmerEvidence{Kind: ev.Kind, Id: ev.ID})
		}
		out.Lines = append(out.Lines, al)
	}
	for _, v := range e.Variants {
		out.Variants = append(out.Variants, api.ArbeitszimmerVariant{Key: api.ArbeitszimmerVariantKey(v.Key),
			Allowed: v.Allowed, Arbeitszimmer: money(v.Arbeitszimmer), TagesDays: int32(v.TagesDays),
			Tages: money(v.Tages), Total: money(v.Total)})
	}
	for _, l := range st.Leases {
		out.Leases = append(out.Leases, api.ArbeitszimmerLease{Id: l.ID, Title: l.Title, AreaM2: apiDec(l.AreaM2),
			StartOn: apiDate(l.StartOn), EndOn: apiDate(l.EndOn)})
	}
	for _, p := range st.Suggested {
		out.Suggested = append(out.Suggested, azPeriodToAPI(p))
	}
	out.SourcesFailed = append(out.SourcesFailed, e.SourcesFailed...)
	return out
}
