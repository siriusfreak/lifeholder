package tax

import (
	"context"

	taxtripsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// The Connect handlers of lifeholder.taxtrips.v1 (ARCH-V2 §7.3, Этап 7), generated once from
// api/tax.yaml and kept by hand: the request goes into its REST request object, the view answers.

// TripRPC is lifeholder.taxtrips.v1.TripService, the trips register's service, which
// internal/taxtrips registers: every RPC runs the view its REST operation runs (views*.go) and
// answers with the same data.
type TripRPC struct{ v views }

var _ taxtripsv1connect.TripServiceHandler = TripRPC{}

// NewTripRPC builds TripService over the use cases.
func NewTripRPC(uc UseCases) TripRPC { return TripRPC{v: views{uc: uc}} }

// ListTaxTrips implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) ListTaxTrips(ctx context.Context, req *taxtripsv1.ListTaxTripsRequest) (*taxtripsv1.ListTaxTripsResponse, error) {
	out, err := r.v.ListTaxTrips(ctx, api.ListTaxTripsRequestObject{Year: req.GetYear()})
	return answer(out, err, "overview", &taxtripsv1.ListTaxTripsResponse{})
}

// CreateTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) CreateTaxTrip(ctx context.Context, req *taxtripsv1.CreateTaxTripRequest) (*taxtripsv1.CreateTaxTripResponse, error) {
	in := api.CreateTaxTripRequestObject{Year: req.GetYear(), Body: new(api.CreateTaxTripJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.CreateTaxTrip(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.CreateTaxTripResponse{})
}

// RefreshTaxTrips implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) RefreshTaxTrips(ctx context.Context, req *taxtripsv1.RefreshTaxTripsRequest) (*taxtripsv1.RefreshTaxTripsResponse, error) {
	out, err := r.v.RefreshTaxTrips(ctx, api.RefreshTaxTripsRequestObject{Year: req.GetYear()})
	return answer(out, err, "overview", &taxtripsv1.RefreshTaxTripsResponse{})
}

// UpdateTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) UpdateTaxTrip(ctx context.Context, req *taxtripsv1.UpdateTaxTripRequest) (*taxtripsv1.UpdateTaxTripResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxTripRequestObject{Id: id, Body: new(api.UpdateTaxTripJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxTrip(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.UpdateTaxTripResponse{})
}

// DeleteTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) DeleteTaxTrip(ctx context.Context, req *taxtripsv1.DeleteTaxTripRequest) (*taxtripsv1.DeleteTaxTripResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.DeleteTaxTrip(ctx, api.DeleteTaxTripRequestObject{Id: id})
	return answer(out, err, "overview", &taxtripsv1.DeleteTaxTripResponse{})
}

// AddTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) AddTaxTripCost(ctx context.Context, req *taxtripsv1.AddTaxTripCostRequest) (*taxtripsv1.AddTaxTripCostResponse, error) {
	in := api.AddTaxTripCostRequestObject{Body: new(api.AddTaxTripCostJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.AddTaxTripCost(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.AddTaxTripCostResponse{})
}

// UpdateTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) UpdateTaxTripCost(ctx context.Context, req *taxtripsv1.UpdateTaxTripCostRequest) (*taxtripsv1.UpdateTaxTripCostResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateTaxTripCostRequestObject{Id: id, Body: new(api.UpdateTaxTripCostJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.UpdateTaxTripCost(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.UpdateTaxTripCostResponse{})
}

// DeleteTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) DeleteTaxTripCost(ctx context.Context, req *taxtripsv1.DeleteTaxTripCostRequest) (*taxtripsv1.DeleteTaxTripCostResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	out, err := r.v.DeleteTaxTripCost(ctx, api.DeleteTaxTripCostRequestObject{Id: id})
	return answer(out, err, "overview", &taxtripsv1.DeleteTaxTripCostResponse{})
}

// SetTaxWorkClaim implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) SetTaxWorkClaim(ctx context.Context, req *taxtripsv1.SetTaxWorkClaimRequest) (*taxtripsv1.SetTaxWorkClaimResponse, error) {
	in := api.SetTaxWorkClaimRequestObject{Year: req.GetYear(), Kind: api.WorkClaimKind(protoconv.Short(req.GetKind())), Body: new(api.SetTaxWorkClaimJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SetTaxWorkClaim(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.SetTaxWorkClaimResponse{})
}

// SetTaxTripApplication implements taxtripsv1connect.TripServiceHandler.
func (r TripRPC) SetTaxTripApplication(ctx context.Context, req *taxtripsv1.SetTaxTripApplicationRequest) (*taxtripsv1.SetTaxTripApplicationResponse, error) {
	id, err := parseID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.SetTaxTripApplicationRequestObject{Id: id, Body: new(api.SetTaxTripApplicationJSONRequestBody)}
	if err := request(req, &in); err != nil {
		return nil, err
	}
	out, err := r.v.SetTaxTripApplication(ctx, in)
	return answer(out, err, "overview", &taxtripsv1.SetTaxTripApplicationResponse{})
}
