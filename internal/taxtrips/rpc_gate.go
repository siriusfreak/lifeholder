package taxtrips

import (
	"context"

	"google.golang.org/protobuf/proto"

	taxtripsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// gatedTripService is the trips register's TripService behind the register gate (ADR 0004 §6): every
// call of a household whose tax system does not list the register (taxsys.RegisterTrips) answers
// tax.not_applicable before it reaches the handler; the year a request names picks the
// catalogue. A handler without a gate (taxsys.RegisterGate) is served as it is.
type gatedTripService struct {
	h    taxtripsv1connect.TripServiceHandler
	gate taxsys.RegisterGate
}

var _ taxtripsv1connect.TripServiceHandler = gatedTripService{}

// gateHandler wraps h in the gate the handler carries (RegisterGate() taxsys.RegisterGate, as the
// tax core's handlers do); h itself when it carries none.
func gateHandler(h taxtripsv1connect.TripServiceHandler) taxtripsv1connect.TripServiceHandler {
	g, ok := h.(interface{ RegisterGate() taxsys.RegisterGate })
	if !ok || g.RegisterGate() == nil {
		return h
	}
	return gatedTripService{h: h, gate: g.RegisterGate()}
}

// check is the gate for one call.
func (g gatedTripService) check(ctx context.Context, req proto.Message) error {
	return taxsys.CheckRequest(ctx, g.gate, taxsys.RegisterTrips, req)
}

// ListTaxTrips implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) ListTaxTrips(ctx context.Context, req *taxtripsv1.ListTaxTripsRequest) (*taxtripsv1.ListTaxTripsResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.ListTaxTrips(ctx, req)
}

// CreateTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) CreateTaxTrip(ctx context.Context, req *taxtripsv1.CreateTaxTripRequest) (*taxtripsv1.CreateTaxTripResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.CreateTaxTrip(ctx, req)
}

// RefreshTaxTrips implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) RefreshTaxTrips(ctx context.Context, req *taxtripsv1.RefreshTaxTripsRequest) (*taxtripsv1.RefreshTaxTripsResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.RefreshTaxTrips(ctx, req)
}

// UpdateTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) UpdateTaxTrip(ctx context.Context, req *taxtripsv1.UpdateTaxTripRequest) (*taxtripsv1.UpdateTaxTripResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.UpdateTaxTrip(ctx, req)
}

// DeleteTaxTrip implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) DeleteTaxTrip(ctx context.Context, req *taxtripsv1.DeleteTaxTripRequest) (*taxtripsv1.DeleteTaxTripResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.DeleteTaxTrip(ctx, req)
}

// AddTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) AddTaxTripCost(ctx context.Context, req *taxtripsv1.AddTaxTripCostRequest) (*taxtripsv1.AddTaxTripCostResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.AddTaxTripCost(ctx, req)
}

// UpdateTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) UpdateTaxTripCost(ctx context.Context, req *taxtripsv1.UpdateTaxTripCostRequest) (*taxtripsv1.UpdateTaxTripCostResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.UpdateTaxTripCost(ctx, req)
}

// DeleteTaxTripCost implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) DeleteTaxTripCost(ctx context.Context, req *taxtripsv1.DeleteTaxTripCostRequest) (*taxtripsv1.DeleteTaxTripCostResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.DeleteTaxTripCost(ctx, req)
}

// SetTaxWorkClaim implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) SetTaxWorkClaim(ctx context.Context, req *taxtripsv1.SetTaxWorkClaimRequest) (*taxtripsv1.SetTaxWorkClaimResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.SetTaxWorkClaim(ctx, req)
}

// SetTaxTripApplication implements taxtripsv1connect.TripServiceHandler.
func (g gatedTripService) SetTaxTripApplication(ctx context.Context, req *taxtripsv1.SetTaxTripApplicationRequest) (*taxtripsv1.SetTaxTripApplicationResponse, error) {
	if err := g.check(ctx, req); err != nil {
		return nil, err
	}
	return g.h.SetTaxTripApplication(ctx, req)
}
