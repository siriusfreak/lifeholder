package tax

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The views of the trips register (§9.38). The use cases are reached through
// tripUseCases, which the Service implements; a UseCases without them answers 404.

// tripUseCases is what the trips handlers need.
type tripUseCases interface {
	TripsOverview(ctx context.Context, sc scope.Scope, year int) (TripOverview, error)
	RefreshTrips(ctx context.Context, sc scope.Scope, year int) (TripRefreshStats, error)
	CreateTrip(ctx context.Context, sc scope.Scope, year int, in TripInput) (TripOverview, error)
	UpdateTrip(ctx context.Context, sc scope.Scope, id uuid.UUID, in TripInput) (TripOverview, error)
	DeleteTrip(ctx context.Context, sc scope.Scope, id uuid.UUID) (TripOverview, error)
	AddTripCost(ctx context.Context, sc scope.Scope, trip, claim *uuid.UUID, in CostInput) (TripOverview, error)
	UpdateTripCost(ctx context.Context, sc scope.Scope, id uuid.UUID, in CostInput, remove bool) (TripOverview, error)
	SetWorkClaim(ctx context.Context, sc scope.Scope, year int, kind ClaimKind, key string, in ClaimInput) (TripOverview, error)
	SetApplicationExcluded(ctx context.Context, sc scope.Scope, id uuid.UUID, excluded bool) (TripOverview, error)
}

var _ tripUseCases = (*Service)(nil)

// tripsCall resolves the scope and the trips use cases.
func (o views) tripsCall(ctx context.Context) (tripUseCases, scope.Scope, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, sc, err
	}
	tu, ok := o.uc.(tripUseCases)
	if !ok {
		return nil, sc, ErrNotFound
	}
	return tu, sc, nil
}

// ListTaxTrips serves the RPC TripService.ListTaxTrips (lifeholder.taxtrips.v1).
func (o views) ListTaxTrips(ctx context.Context, req api.ListTaxTripsRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.TripsOverview(ctx, sc, int(req.Year))
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// RefreshTaxTrips serves the RPC TripService.RefreshTaxTrips (lifeholder.taxtrips.v1).
func (o views) RefreshTaxTrips(ctx context.Context, req api.RefreshTaxTripsRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	if _, err := tu.RefreshTrips(ctx, sc, int(req.Year)); err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.TripsOverview(ctx, sc, int(req.Year))
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// CreateTaxTrip serves the RPC TripService.CreateTaxTrip (lifeholder.taxtrips.v1).
func (o views) CreateTaxTrip(ctx context.Context, req api.CreateTaxTripRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	in, err := tripInputFromAPI(req.Body)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.CreateTrip(ctx, sc, int(req.Year), in)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// UpdateTaxTrip serves the RPC TripService.UpdateTaxTrip (lifeholder.taxtrips.v1).
func (o views) UpdateTaxTrip(ctx context.Context, req api.UpdateTaxTripRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	in, err := tripInputFromAPI(req.Body)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.UpdateTrip(ctx, sc, req.Id, in)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// DeleteTaxTrip serves the RPC TripService.DeleteTaxTrip (lifeholder.taxtrips.v1).
func (o views) DeleteTaxTrip(ctx context.Context, req api.DeleteTaxTripRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.DeleteTrip(ctx, sc, req.Id)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// AddTaxTripCost serves the RPC TripService.AddTaxTripCost (lifeholder.taxtrips.v1).
func (o views) AddTaxTripCost(ctx context.Context, req api.AddTaxTripCostRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	if req.Body == nil {
		return api.TripOverview{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in, err := costInputFromAPI(req.Body)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.AddTripCost(ctx, sc, req.Body.TripId, req.Body.ClaimId, in)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// UpdateTaxTripCost serves the RPC TripService.UpdateTaxTripCost (lifeholder.taxtrips.v1).
func (o views) UpdateTaxTripCost(ctx context.Context, req api.UpdateTaxTripCostRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	if req.Body == nil {
		return api.TripOverview{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in, err := costInputFromAPI(req.Body)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.UpdateTripCost(ctx, sc, req.Id, in, false)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// DeleteTaxTripCost serves the RPC TripService.DeleteTaxTripCost (lifeholder.taxtrips.v1).
func (o views) DeleteTaxTripCost(ctx context.Context, req api.DeleteTaxTripCostRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	ov, err := tu.UpdateTripCost(ctx, sc, req.Id, CostInput{}, true)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// SetTaxWorkClaim serves the RPC TripService.SetTaxWorkClaim (lifeholder.taxtrips.v1).
func (o views) SetTaxWorkClaim(ctx context.Context, req api.SetTaxWorkClaimRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	b := req.Body
	if b == nil {
		return api.TripOverview{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in := ClaimInput{Share: b.Share, Note: b.Note, ClearCnt: b.CountDetected != nil && *b.CountDetected}
	if b.Status != nil {
		in.Status = ptr(ClaimStatus(*b.Status))
	}
	if b.Count != nil {
		in.Count = ptr(int(*b.Count))
	}
	if b.Persons != nil {
		in.Persons = ptr(int(*b.Persons))
	}
	if in.Rate, err = parseDecimal(b.Rate, "rate"); err != nil {
		return api.TripOverview{}, err
	}
	if in.Extra, err = parseDecimal(b.Extra, "extra"); err != nil {
		return api.TripOverview{}, err
	}
	key := ""
	if req.Params.Key != nil {
		key = req.Params.Key.Format(time.DateOnly)
	}
	ov, err := tu.SetWorkClaim(ctx, sc, int(req.Year), ClaimKind(req.Kind), key, in)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// SetTaxTripApplication serves the RPC TripService.SetTaxTripApplication (lifeholder.taxtrips.v1).
func (o views) SetTaxTripApplication(ctx context.Context, req api.SetTaxTripApplicationRequestObject) (api.TripOverview, error) {
	tu, sc, err := o.tripsCall(ctx)
	if err != nil {
		return api.TripOverview{}, err
	}
	if req.Body == nil {
		return api.TripOverview{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	ov, err := tu.SetApplicationExcluded(ctx, sc, req.Id, req.Body.Excluded)
	if err != nil {
		return api.TripOverview{}, err
	}
	return tripOverviewToAPI(ov), nil
}

// --- mapping ---

func tripInputFromAPI(b *api.TripInput) (TripInput, error) {
	if b == nil {
		return TripInput{}, fmt.Errorf("%w: body", ErrInvalid)
	}
	in := TripInput{StartOn: dateOf(b.StartOn), EndOn: dateOf(b.EndOn), Title: b.Title, Destination: b.Destination,
		RateKey: b.RateKey, HotelBreakfast: b.HotelBreakfast, ReimbursementKnown: b.ReimbursementKnown, Note: b.Note}
	if b.Kind != nil {
		in.Kind = ptr(TripKind(*b.Kind))
	}
	if b.Status != nil {
		in.Status = ptr(TripStatus(*b.Status))
	}
	intp := func(v *int32) *int {
		if v == nil {
			return nil
		}
		return ptr(int(*v))
	}
	in.Breakfasts, in.Lunches, in.Dinners = intp(b.Breakfasts), intp(b.Lunches), intp(b.Dinners)
	var err error
	if in.CarKm, err = parseDecimal(b.CarKm, "car_km"); err != nil {
		return in, err
	}
	if in.ReimbursedTravel, err = parseDecimal(b.ReimbursedTravel, "reimbursed_travel"); err != nil {
		return in, err
	}
	in.ReimbursedMeals, err = parseDecimal(b.ReimbursedMeals, "reimbursed_meals")
	return in, err
}

func costInputFromAPI(b *api.TripCostInput) (CostInput, error) {
	in := CostInput{Label: b.Label, On: dateOf(b.On), Breakfast: b.Breakfast}
	if b.Kind != nil {
		in.Kind = ptr(CostKind(*b.Kind))
	}
	if b.Status != nil {
		in.Status = ptr(CostStatus(*b.Status))
	}
	var err error
	in.Amount, err = parseDecimal(b.Amount, "amount")
	return in, err
}

func apiDay(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func dstr(d decimal.Decimal) string { return d.StringFixed(2) }

func tripCostsToAPI(cs []TripCost) []api.TripCost {
	out := make([]api.TripCost, 0, len(cs))
	for _, c := range cs {
		a := api.TripCost{Id: c.ID, Kind: api.TripCostKind(c.Kind), SourceKind: c.SourceKind, SourceId: c.SourceID,
			Label: c.Label, On: apiDay(c.On), Amount: dstr(c.Amount), Breakfast: c.Breakfast, Status: api.TripCostStatus(c.Status)}
		if c.URL != "" {
			a.Url = ptr(c.URL)
		}
		out = append(out, a)
	}
	return out
}

func tripTotalsToAPI(t TripTotals) api.TripTotals {
	return api.TripTotals{Trips: int32(t.Trips), Fahrt: dstr(t.Fahrt), Lodging: dstr(t.Lodging), Other: dstr(t.Other),
		Travel: dstr(t.Travel()), ReimbTravel: dstr(t.ReimbTravel), DaysOver8h: int32(t.DaysOver8h), DaysArrdep: int32(t.DaysArrDep),
		DaysFull: int32(t.DaysFull), MealsOver8h: dstr(t.MealsOver8h), MealsArrdep: dstr(t.MealsArrDep), MealsFull: dstr(t.MealsFull),
		MealCut: dstr(t.MealCut), MealsForeign: dstr(t.MealsForeign), ReimbMeals: dstr(t.ReimbMeals), Limited: int32(t.Limited),
		Net: dstr(t.Net)}
}

func claimToAPI(c WorkClaim, exists bool) api.WorkClaim {
	out := api.WorkClaim{Exists: exists, Status: api.WorkClaimStatus(ClaimSuggested), Share: c.Share, Extra: dstr(c.Extra), Note: c.Note}
	if exists {
		out.Id, out.Status = ptr(c.ID), api.WorkClaimStatus(c.Status)
	}
	return out
}

func tripOverviewToAPI(ov TripOverview) api.TripOverview {
	out := api.TripOverview{Year: int32(ov.Year), Trips: []api.Trip{}, Moves: []api.TripMove{},
		TripsClaim: claimToAPI(ov.TripsClaim, ov.HasClaim), Accepted: tripTotalsToAPI(ov.Accepted), Open: tripTotalsToAPI(ov.Open)}
	params := append(ov.Params.List(), NamedParam{"verpflegung_8h", ov.Extra.VerpflegungPartial},
		NamedParam{"verpflegung_24h", ov.Extra.VerpflegungFull}, NamedParam{"verpflegung_months", ov.Extra.VerpflegungMonths})
	for _, np := range params {
		out.Params = append(out.Params, api.TaxParam{Key: np.Key, Value: np.Value.String(), Unit: np.Unit, Source: sourceToAPI(np.Source)})
	}
	for _, v := range ov.Trips {
		c := v.Calc
		days := make([]api.TripDay, 0, len(c.Days))
		for _, d := range c.Days {
			days = append(days, api.TripDay{Date: apiDay(d.Date), Rate: api.TripDayRate(d.Rate), Allowance: dstr(d.Allowance),
				Cut: dstr(d.Cut), Limited: d.Limited, Overlap: d.Overlap, OtherYear: d.OtherYear})
		}
		t := v.Trip
		out.Trips = append(out.Trips, api.Trip{Id: t.ID, Kind: api.TripKind(t.Kind), Source: api.TripSource(t.Source),
			StartOn: apiDay(t.StartOn), EndOn: apiDay(t.EndOn), Title: t.Title, Destination: t.Destination, RateKey: t.RateKey,
			CarKm: t.CarKm.String(), Breakfasts: int32(t.Breakfasts), Lunches: int32(t.Lunches), Dinners: int32(t.Dinners),
			HotelBreakfast: t.HotelBreakfast, ReimbursedTravel: dstr(t.ReimbursedTravel), ReimbursedMeals: dstr(t.ReimbursedMeals),
			ReimbursementKnown: t.ReimbursementKnown, Status: api.TripStatus(t.Status), Note: t.Note, Costs: tripCostsToAPI(t.Costs),
			Calc: api.TripCalc{Days: days, Foreign: c.Foreign, RateFull: dstr(c.Rate.Full.Value), RatePartial: dstr(c.Rate.Partial.Value),
				RateFallback: c.Rate.Fallback, Meals: dstr(c.Meals), MealCut: dstr(c.MealCut), Fahrt: dstr(c.Fahrt), Car: dstr(c.Car),
				Lodging: dstr(c.Lodging), BreakfastCut: dstr(c.BreakfastCut), Other: dstr(c.Other), Credits: dstr(c.Credits),
				ReimbTravel: dstr(c.ReimbTravel), ReimbMeals: dstr(c.ReimbMeals), Net: dstr(c.Net), Limited: int32(c.Limited),
				Overlap: int32(c.Overlap)}})
	}
	a := ov.Application
	apps := api.TripApplications{Claim: claimToAPI(a.Claim, a.Exists), Detected: int32(a.Detected), Interviews: int32(a.Interviews),
		Count: int32(a.Count), CountManual: a.Claim.Count != nil, Rate: dstr(a.Rate), Amount: dstr(a.Amount),
		InterviewTrips: dstr(a.InterviewTrips),
		Mails:          []api.TripApplicationMail{}}
	for _, m := range a.Items {
		apps.Mails = append(apps.Mails, api.TripApplicationMail{Id: m.ID, EmailId: ptr(m.EmailID), ReceivedOn: apiDay(m.ReceivedOn),
			Kind: api.TripApplicationMailKind(m.Kind), Portal: m.Portal, Excluded: m.Excluded})
	}
	out.Applications = apps
	for _, m := range ov.Moves {
		persons := 1
		if m.Claim.Persons != nil {
			persons = *m.Claim.Persons
		}
		key := m.Claim.Key
		day, _ := time.Parse(time.DateOnly, key)
		out.Moves = append(out.Moves, api.TripMove{Key: apiDay(day), Claim: claimToAPI(m.Claim, true), Persons: int32(persons),
			Pauschale: dstr(m.Pauschale.Value), PauschaleSource: sourceToAPI(m.Pauschale.Source), Removal: dstr(m.Removal),
			Amount: dstr(m.Amount), Costs: tripCostsToAPI(m.Claim.Costs)})
	}
	for _, r := range ov.Rates {
		out.Rates = append(out.Rates, api.TripRate{Key: r.Key, Full: dstr(r.Full.Value), Partial: dstr(r.Partial.Value)})
	}
	if out.Rates == nil {
		out.Rates = []api.TripRate{}
	}
	return out
}
