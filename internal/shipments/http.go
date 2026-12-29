package shipments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/shipments/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Add(ctx context.Context, sc scope.Scope, in AddInput) (Shipment, bool, error)
	List(ctx context.Context, sc scope.Scope, f ListFilter) (Page, error)
	Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (Shipment, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, p Patch) (Shipment, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Refresh(ctx context.Context, sc scope.Scope, id uuid.UUID) (Shipment, error)
	Carriers() Carriers
}

// Server implements the generated strict server.
type Server struct {
	uc UseCases
	// pc are the orders, returns and warranty use cases (nil: those routes answer purchases_off).
	pc  PurchaseUseCases
	now func() time.Time
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter; uc also serves the purchases when it implements them.
func NewServer(uc UseCases) *Server {
	s := &Server{uc: uc, now: time.Now}
	if c, ok := uc.(interface{ Now() time.Time }); ok {
		s.now = c.Now
	}
	if pc, ok := uc.(PurchaseUseCases); ok {
		s.pc = pc
	}
	return s
}

// maxBody bounds JSON request bodies; the largest is a few hundred bytes.
const maxBody = 16 << 10

// Mount registers the shipments routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes the UI translates (error.<code>);
// ok is false for unexpected errors (500, logged).
func errProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this parcel")
	case errors.Is(err, ErrBadNumber):
		return p(http.StatusUnprocessableEntity, "bad_tracking_number", "not a tracking number")
	case errors.Is(err, ErrUnknownCarrier):
		return p(http.StatusUnprocessableEntity, "unknown_carrier", "choose the carrier")
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrBadCursor):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ListShipments implements api.StrictServerInterface.
func (s *Server) ListShipments(ctx context.Context, req api.ListShipmentsRequestObject) (api.ListShipmentsResponseObject, error) {
	fail := func(err error) (api.ListShipmentsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListShipmentsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	q := req.Params
	if (q.Scope != nil && !q.Scope.Valid()) || (q.Limit != nil && (*q.Limit < 1 || *q.Limit > 500)) {
		return fail(fmt.Errorf("%w: query parameter out of range", ErrInvalid))
	}
	f := ListFilter{}
	if q.Scope != nil {
		f.Scope = ListScope(*q.Scope)
	}
	if q.Active != nil {
		f.ActiveOnly = *q.Active
	}
	if q.Cursor != nil {
		f.Cursor = *q.Cursor
	}
	if q.Limit != nil {
		f.Limit = int(*q.Limit)
	}
	page, err := s.uc.List(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	carriers := s.uc.Carriers()
	out := api.ListShipments200JSONResponse{Items: make([]api.Shipment, len(page.Items)), Total: page.Total}
	for i, sh := range page.Items {
		out.Items[i] = s.toAPI(sh, sc, carriers)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// AddShipment implements api.StrictServerInterface.
func (s *Server) AddShipment(ctx context.Context, req api.AddShipmentRequestObject) (api.AddShipmentResponseObject, error) {
	fail := func(err error) (api.AddShipmentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.AddShipmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	b := req.Body
	in := AddInput{TrackingNumber: b.TrackingNumber, Label: deref(b.Label), Shop: deref(b.Shop), OrderRef: deref(b.OrderRef)}
	if b.Carrier != nil {
		in.Carrier = CarrierID(*b.Carrier)
	}
	if b.Visibility != nil {
		in.Visibility = scope.Visibility(*b.Visibility)
	}
	sh, created, err := s.uc.Add(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	if created {
		return api.AddShipment201JSONResponse(s.toAPI(sh, sc, s.uc.Carriers())), nil
	}
	return api.AddShipment200JSONResponse(s.toAPI(sh, sc, s.uc.Carriers())), nil
}

// ListCarriers implements api.StrictServerInterface.
func (s *Server) ListCarriers(ctx context.Context, _ api.ListCarriersRequestObject) (api.ListCarriersResponseObject, error) {
	if _, err := scope.Require(ctx); err != nil {
		pr, _ := errProblem(err)
		return api.ListCarriersdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	cs := s.uc.Carriers()
	out := make(api.ListCarriers200JSONResponse, len(AllCarriers))
	for i, id := range AllCarriers {
		out[i] = api.CarrierInfo{Id: api.Carrier(id), Name: id.DisplayName(), ApiTracking: cs.APITracked(id)}
	}
	return out, nil
}

// DetectCarrier implements api.StrictServerInterface.
func (s *Server) DetectCarrier(ctx context.Context, req api.DetectCarrierRequestObject) (api.DetectCarrierResponseObject, error) {
	if _, err := scope.Require(ctx); err != nil {
		pr, _ := errProblem(err)
		return api.DetectCarrierdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	n, ok := NormalizeNumber(req.Params.Number)
	out := api.DetectCarrier200JSONResponse{Number: n, Valid: ok, Carriers: []api.Carrier{}}
	if ok {
		for _, c := range Detect(n, "") {
			out.Carriers = append(out.Carriers, api.Carrier(c))
		}
	}
	return out, nil
}

// GetShipment implements api.StrictServerInterface.
func (s *Server) GetShipment(ctx context.Context, req api.GetShipmentRequestObject) (api.GetShipmentResponseObject, error) {
	fail := func(err error) (api.GetShipmentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetShipmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	sh, err := s.uc.Get(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := s.toAPI(sh, sc, s.uc.Carriers())
	evs := make([]api.TrackingEvent, len(sh.Events))
	for i, e := range sh.Events {
		evs[i] = api.TrackingEvent{At: e.At, Status: api.Status(e.Code), Description: e.Description, Location: optional(e.Location)}
	}
	out.Events = &evs
	return api.GetShipment200JSONResponse(out), nil
}

// UpdateShipment implements api.StrictServerInterface.
func (s *Server) UpdateShipment(ctx context.Context, req api.UpdateShipmentRequestObject) (api.UpdateShipmentResponseObject, error) {
	fail := func(err error) (api.UpdateShipmentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UpdateShipmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p Patch
	if req.Body != nil {
		p.Label = req.Body.Label
		if req.Body.Carrier != nil {
			c := CarrierID(*req.Body.Carrier)
			p.Carrier = &c
		}
		if req.Body.Visibility != nil {
			v := scope.Visibility(*req.Body.Visibility)
			p.Visibility = &v
		}
	}
	sh, err := s.uc.Update(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateShipment200JSONResponse(s.toAPI(sh, sc, s.uc.Carriers())), nil
}

// DeleteShipment implements api.StrictServerInterface.
func (s *Server) DeleteShipment(ctx context.Context, req api.DeleteShipmentRequestObject) (api.DeleteShipmentResponseObject, error) {
	fail := func(err error) (api.DeleteShipmentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteShipmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.Delete(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteShipment204Response{}, nil
}

// RefreshShipment implements api.StrictServerInterface.
func (s *Server) RefreshShipment(ctx context.Context, req api.RefreshShipmentRequestObject) (api.RefreshShipmentResponseObject, error) {
	fail := func(err error) (api.RefreshShipmentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.RefreshShipmentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	sh, err := s.uc.Refresh(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.RefreshShipment202JSONResponse(s.toAPI(sh, sc, s.uc.Carriers())), nil
}

func (s *Server) toAPI(sh Shipment, sc scope.Scope, cs Carriers) api.Shipment {
	out := api.Shipment{
		Id: sh.ID, OwnerId: sh.OwnerID, IsMine: sh.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(sh.Visibility), Carrier: api.Carrier(sh.Carrier), CarrierName: sh.Carrier.DisplayName(),
		TrackingNumber: sh.TrackingNumber, TrackingUrl: sh.Carrier.TrackingURL(sh.TrackingNumber), Label: sh.Label,
		Status: api.Status(sh.Status), StatusText: sh.StatusText, ApiTracking: cs.APITracked(sh.Carrier),
		EtaFrom: sh.ETAFrom, EtaTo: sh.ETATo, PickupPoint: optional(sh.PickupPoint), LastEventAt: sh.LastEventAt,
		LastCheckedAt: sh.LastCheckedAt, DeliveredAt: sh.DeliveredAt, Source: api.Source(sh.Source),
		DaysSinceNews: sh.DaysSinceNews(s.now()), CreatedAt: sh.CreatedAt, UpdatedAt: sh.UpdatedAt,
	}
	if sh.ClosedReason != ClosedNone {
		r := api.ClosedReason(sh.ClosedReason)
		out.ClosedReason = &r
	}
	if sh.Order != nil {
		out.Order = &api.OrderRef{Shop: sh.Order.Shop, ShopName: ShopDisplayName(sh.Order.Shop), OrderRef: sh.Order.OrderRef}
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
