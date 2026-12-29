package shipments

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/types/known/timestamppb"

	shipv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1/shipmentsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/page"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.shipments.v1.ShipmentService for the web app (ARCH-V2 §7.3, Этап 4)
// over the same use cases as the REST Server (parcels, and orders and returns when the service
// serves them), which stays until the web app has moved over. Carrier calls are the use cases'
// own: a refresh asks the parcel's carrier, nothing else. Request shapes are protovalidate's;
// errors carry the codes of REST's problems.
type RPCServer struct{ srv *Server }

var _ shipmentsv1connect.ShipmentServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the use cases NewServer takes.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{srv: NewServer(uc)} }

// Register adds ShipmentService to server.
func (s *RPCServer) Register(server *connect.Server) {
	shipmentsv1connect.RegisterShipmentServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem (from problemOf) answers
// with.
func rpcError(err error, problemOf func(error) (problemResponse, bool)) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	pr, ok := problemOf(err)
	if !ok || pr.body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.body.Code)
	if !ok {
		return err
	}
	msg := ""
	if pr.body.Detail != nil {
		msg = *pr.body.Detail
	}
	return apperr.New(spec.Code, msg).WithCause(err)
}

// call runs fn in the caller's scope and maps its error as the parcels' REST handlers do.
func call[R any](ctx context.Context, fn func(sc scope.Scope) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err, errProblem)
}

// callPurchases runs fn with the orders and returns use cases, mapping errors as their REST
// handlers do (purchases_off when the service has none).
func callPurchases[R any](ctx context.Context, s *Server, fn func(sc scope.Scope, pc PurchaseUseCases) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var pc PurchaseUseCases
		if pc, err = s.purchases(); err == nil {
			var r R
			if r, err = fn(sc, pc); err == nil {
				return r, nil
			}
		}
	}
	var zero R
	return zero, rpcError(err, purchaseProblem)
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

func parseOptionalID(field string, s *string) (*uuid.UUID, error) {
	if s == nil {
		return nil, nil
	}
	id, err := parseID(field, *s)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func tsOpt(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

func dayOf(t time.Time) string { return clock.FormatDate(t) }

func dayOpt(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func idOpt(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

// moneyOf is an amount in its currency with two decimals, as REST writes it.
func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	return pmoney.ToProto(pmoney.New(d.Round(2), currency))
}

func moneyOpt(d *decimal.Decimal, currency string) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyOf(*d, currency)
}

func visibilityOf(v scope.Visibility) commonv1.Visibility {
	return protoconv.Of[commonv1.Visibility](string(v))
}

func (s *RPCServer) shipmentToProto(sh Shipment, sc scope.Scope, cs Carriers) *shipv1.Shipment {
	out := &shipv1.Shipment{Id: sh.ID.String(), OwnerId: sh.OwnerID.String(), IsMine: sh.OwnerID == sc.UserID,
		Visibility: visibilityOf(sh.Visibility), Carrier: protoconv.Of[shipv1.Carrier](string(sh.Carrier)), CarrierName: sh.Carrier.DisplayName(),
		CarrierKey:     string(sh.Carrier),
		TrackingNumber: sh.TrackingNumber, TrackingUrl: sh.Carrier.TrackingURL(sh.TrackingNumber), Label: sh.Label,
		Status: protoconv.Of[shipv1.Status](string(sh.Status)), StatusText: sh.StatusText, ApiTracking: cs.APITracked(sh.Carrier),
		EtaFrom: tsOpt(sh.ETAFrom), EtaTo: tsOpt(sh.ETATo), PickupPoint: optional(sh.PickupPoint), LastEventAt: tsOpt(sh.LastEventAt),
		LastCheckedAt: tsOpt(sh.LastCheckedAt), DeliveredAt: tsOpt(sh.DeliveredAt), Source: protoconv.Of[shipv1.Source](string(sh.Source)),
		DaysSinceNews: int32(sh.DaysSinceNews(s.srv.now())), CreatedAt: timestamppb.New(sh.CreatedAt), UpdatedAt: timestamppb.New(sh.UpdatedAt)}
	if sh.ClosedReason != ClosedNone {
		r := protoconv.Of[shipv1.ClosedReason](string(sh.ClosedReason))
		out.ClosedReason = &r
	}
	if sh.Order != nil {
		out.Order = &shipv1.OrderRef{Shop: sh.Order.Shop, ShopName: ShopDisplayName(sh.Order.Shop), OrderRef: sh.Order.OrderRef}
	}
	return out
}

// shipment answers a use case's parcel.
func (s *RPCServer) shipment(ctx context.Context, rawID string, fn func(sc scope.Scope, id uuid.UUID) (Shipment, error)) (*shipv1.Shipment, error) {
	return call(ctx, func(sc scope.Scope) (*shipv1.Shipment, error) {
		id, err := parseID("id", rawID)
		if err != nil {
			return nil, err
		}
		sh, err := fn(sc, id)
		if err != nil {
			return nil, err
		}
		return s.shipmentToProto(sh, sc, s.srv.uc.Carriers()), nil
	})
}

// ListShipments implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) ListShipments(ctx context.Context, req *shipv1.ListShipmentsRequest) (*shipv1.ListShipmentsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*shipv1.ListShipmentsResponse, error) {
		f := ListFilter{Scope: ListScope(protoconv.Short(req.GetScope())), ActiveOnly: req.GetActive(), Cursor: req.GetPageToken(),
			Limit: page.Size(req.GetPageSize())}
		pg, err := s.srv.uc.List(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		cs := s.srv.uc.Carriers()
		out := &shipv1.ListShipmentsResponse{Items: make([]*shipv1.Shipment, len(pg.Items)), Page: page.Info(pg.NextCursor, pg.Total, false)}
		for i, sh := range pg.Items {
			out.Items[i] = s.shipmentToProto(sh, sc, cs)
		}
		return out, nil
	})
}

// AddShipment implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) AddShipment(ctx context.Context, req *shipv1.AddShipmentRequest) (*shipv1.AddShipmentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*shipv1.AddShipmentResponse, error) {
		in := AddInput{TrackingNumber: req.GetTrackingNumber(), Label: req.GetLabel(), Shop: req.GetShop(), OrderRef: req.GetOrderRef(),
			Carrier: CarrierID(protoconv.Short(req.GetCarrier())), Visibility: scope.Visibility(protoconv.Short(req.GetVisibility()))}
		sh, created, err := s.srv.uc.Add(ctx, sc, in)
		if err != nil {
			return nil, err
		}
		return &shipv1.AddShipmentResponse{Shipment: s.shipmentToProto(sh, sc, s.srv.uc.Carriers()), Created: created}, nil
	})
}

// ListCarriers implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) ListCarriers(ctx context.Context, _ *shipv1.ListCarriersRequest) (*shipv1.ListCarriersResponse, error) {
	return call(ctx, func(scope.Scope) (*shipv1.ListCarriersResponse, error) {
		cs := s.srv.uc.Carriers()
		known := AllCarriers
		if k, ok := s.srv.uc.(interface{ KnownCarriers() []CarrierID }); ok {
			known = k.KnownCarriers() // and the carriers plugins register
		}
		out := &shipv1.ListCarriersResponse{Items: make([]*shipv1.CarrierInfo, len(known))}
		for i, id := range known {
			out.Items[i] = &shipv1.CarrierInfo{Id: protoconv.Of[shipv1.Carrier](string(id)), Name: id.DisplayName(),
				ApiTracking: cs.APITracked(id), IdKey: string(id)}
		}
		return out, nil
	})
}

// DetectCarrier implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) DetectCarrier(ctx context.Context, req *shipv1.DetectCarrierRequest) (*shipv1.DetectCarrierResponse, error) {
	return call(ctx, func(scope.Scope) (*shipv1.DetectCarrierResponse, error) {
		n, ok := NormalizeNumber(req.GetNumber())
		out := &shipv1.DetectCarrierResponse{Number: n, Valid: ok}
		if ok {
			for _, c := range Detect(n, "") {
				out.Carriers = append(out.Carriers, protoconv.Of[shipv1.Carrier](string(c)))
				out.CarrierKeys = append(out.CarrierKeys, string(c))
			}
		}
		return out, nil
	})
}

// GetShipment implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) GetShipment(ctx context.Context, req *shipv1.GetShipmentRequest) (*shipv1.GetShipmentResponse, error) {
	var events []Event
	sh, err := s.shipment(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Shipment, error) {
		sh, err := s.srv.uc.Get(ctx, sc, id)
		events = sh.Events
		return sh, err
	})
	if err != nil {
		return nil, err
	}
	sh.Events = make([]*shipv1.TrackingEvent, len(events))
	for i, e := range events {
		sh.Events[i] = &shipv1.TrackingEvent{At: timestamppb.New(e.At), Status: protoconv.Of[shipv1.Status](string(e.Code)),
			Description: e.Description, Location: optional(e.Location)}
	}
	return &shipv1.GetShipmentResponse{Shipment: sh}, nil
}

// UpdateShipment implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) UpdateShipment(ctx context.Context, req *shipv1.UpdateShipmentRequest) (*shipv1.UpdateShipmentResponse, error) {
	sh, err := s.shipment(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Shipment, error) {
		p := Patch{Label: req.Label}
		if req.Carrier != nil {
			c := CarrierID(protoconv.Short(req.GetCarrier()))
			p.Carrier = &c
		}
		if req.Visibility != nil {
			v := scope.Visibility(protoconv.Short(req.GetVisibility()))
			p.Visibility = &v
		}
		return s.srv.uc.Update(ctx, sc, id, p)
	})
	if err != nil {
		return nil, err
	}
	return &shipv1.UpdateShipmentResponse{Shipment: sh}, nil
}

// DeleteShipment implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) DeleteShipment(ctx context.Context, req *shipv1.DeleteShipmentRequest) (*shipv1.DeleteShipmentResponse, error) {
	return call(ctx, func(sc scope.Scope) (*shipv1.DeleteShipmentResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		return &shipv1.DeleteShipmentResponse{}, s.srv.uc.Delete(ctx, sc, id)
	})
}

// RefreshShipment implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) RefreshShipment(ctx context.Context, req *shipv1.RefreshShipmentRequest) (*shipv1.RefreshShipmentResponse, error) {
	sh, err := s.shipment(ctx, req.GetId(), func(sc scope.Scope, id uuid.UUID) (Shipment, error) { return s.srv.uc.Refresh(ctx, sc, id) })
	if err != nil {
		return nil, err
	}
	return &shipv1.RefreshShipmentResponse{Shipment: sh}, nil
}

func purchaseToProto(p Purchase, sc scope.Scope) *shipv1.Purchase {
	out := &shipv1.Purchase{Id: p.ID.String(), IsMine: p.OwnerID == sc.UserID, Visibility: visibilityOf(p.Visibility), Shop: p.Shop,
		ShopName: p.ShopName(), OrderRef: p.OrderRef, Items: p.Items, Total: moneyOpt(p.Total, p.Currency), Currency: p.Currency,
		OrderedOn: dayOpt(p.OrderedOn), DeliveredOn: dayOpt(p.DeliveredOn), Delivery: protoconv.Of[shipv1.DeliverySource](string(p.Delivery)),
		ShipmentCount: int32(p.ShipmentCount), GarantieMonths: int32(p.GarantieMonths), Hidden: p.Hidden, ExtractionId: idOpt(p.ExtractionID),
		DocumentId: idOpt(p.DocumentID), ReturnId: idOpt(p.ReturnID)}
	if p.GarantieSource != "" {
		g := protoconv.Of[shipv1.GarantieSource](p.GarantieSource)
		out.GarantieSource = &g
	}
	if p.ReturnStatus != "" {
		st := protoconv.Of[shipv1.ReturnStatus](string(p.ReturnStatus))
		out.ReturnStatus = &st
	}
	if w := p.Warranty; w != nil {
		out.Warranty = &shipv1.Warranty{WithdrawalUntil: dayOf(w.WithdrawalUntil), PresumptionUntil: dayOf(w.PresumptionUntil),
			WarrantyUntil: dayOf(w.WarrantyUntil), GarantieUntil: dayOpt(w.GarantieUntil)}
	}
	return out
}

func returnToProto(r Return, pc PurchaseUseCases) *shipv1.Return {
	return &shipv1.Return{Id: r.ID.String(), OrderId: idOpt(r.OrderID), ShipmentId: idOpt(r.ShipmentID), Merchant: r.Merchant,
		OrderRef: r.OrderRef, Item: r.Item, ExpectedAmount: moneyOpt(r.ExpectedAmount, r.Currency), Currency: r.Currency,
		StartedOn: dayOf(r.StartedOn), Source: protoconv.Of[shipv1.ReturnSource](r.Source), StartEmailId: idOpt(r.StartEmailID),
		RefundEmailId: idOpt(r.RefundEmailID), RefundAnnouncedOn: dayOpt(r.RefundAnnouncedOn), RefundTransactionId: idOpt(r.RefundTxID),
		RefundAmount: moneyOpt(r.RefundAmount, r.Currency), RefundedOn: dayOpt(r.RefundedOn),
		Status: protoconv.Of[shipv1.ReturnStatus](string(r.Status)), Manual: r.Manual, WaitingDays: int32(r.Waiting(pc.Today())),
		Overdue: pc.IsOverdue(r)}
}

// ListPurchases implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) ListPurchases(ctx context.Context, req *shipv1.ListPurchasesRequest) (*shipv1.ListPurchasesResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.ListPurchasesResponse, error) {
		f := PurchasesActive
		if req.Filter != nil {
			f = PurchaseFilter(protoconv.Short(req.GetFilter()))
		}
		list, err := pc.ListPurchases(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := &shipv1.ListPurchasesResponse{Items: make([]*shipv1.Purchase, len(list))}
		for i, p := range list {
			out.Items[i] = purchaseToProto(p, sc)
		}
		return out, nil
	})
}

// GetPurchaseSummary implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) GetPurchaseSummary(ctx context.Context, _ *shipv1.GetPurchaseSummaryRequest) (*shipv1.GetPurchaseSummaryResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.GetPurchaseSummaryResponse, error) {
		sum, err := pc.Summary(ctx, sc)
		if err != nil {
			return nil, err
		}
		out := &shipv1.GetPurchaseSummaryResponse{Awaiting: int32(sum.Awaiting), Announced: int32(sum.Announced), Overdue: int32(sum.Overdue),
			Expected: moneyOf(sum.Expected, "EUR"), Covered: int32(sum.Covered), Returns: make([]*shipv1.Return, len(sum.Returns)),
			Ending: make([]*shipv1.EndingSoon, len(sum.Ending))}
		for i, r := range sum.Returns {
			out.Returns[i] = returnToProto(r, pc)
		}
		for i, e := range sum.Ending {
			out.Ending[i] = &shipv1.EndingSoon{PurchaseId: e.PurchaseID.String(), Title: e.Title, Shop: e.Shop,
				Kind: protoconv.Of[shipv1.EndingKind](e.Kind), Date: dayOf(e.Date)}
		}
		return out, nil
	})
}

// CheckPurchases implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) CheckPurchases(ctx context.Context, _ *shipv1.CheckPurchasesRequest) (*shipv1.CheckPurchasesResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.CheckPurchasesResponse, error) {
		return &shipv1.CheckPurchasesResponse{}, pc.QueuePurchaseSync(ctx, sc)
	})
}

// UpdatePurchase implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) UpdatePurchase(ctx context.Context, req *shipv1.UpdatePurchaseRequest) (*shipv1.UpdatePurchaseResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.UpdatePurchaseResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		p := PurchasePatch{Hidden: req.Hidden, ClearDelivered: req.GetResetDeliveredOn()}
		if req.GarantieMonths != nil {
			m := int(req.GetGarantieMonths())
			p.GarantieMonths = &m
		}
		if req.DeliveredOn != nil {
			d, err := clock.ParseDate(req.GetDeliveredOn())
			if err != nil {
				return nil, apperr.Under("delivered_on", err)
			}
			p.DeliveredOn = &d
		}
		if p.ClearDelivered && p.DeliveredOn != nil {
			return nil, fmt.Errorf("%w: delivered_on and reset_delivered_on together", ErrInvalid)
		}
		out, err := pc.UpdatePurchase(ctx, sc, id, p)
		if err != nil {
			return nil, err
		}
		return &shipv1.UpdatePurchaseResponse{Purchase: purchaseToProto(out, sc)}, nil
	})
}

// ListReturns implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) ListReturns(ctx context.Context, req *shipv1.ListReturnsRequest) (*shipv1.ListReturnsResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.ListReturnsResponse, error) {
		f := ReturnsCurrent
		if req.Filter != nil {
			f = ReturnFilter(protoconv.Short(req.GetFilter()))
		}
		list, err := pc.ListReturns(ctx, sc, f)
		if err != nil {
			return nil, err
		}
		out := &shipv1.ListReturnsResponse{Items: make([]*shipv1.Return, len(list))}
		for i, r := range list {
			out.Items[i] = returnToProto(r, pc)
		}
		return out, nil
	})
}

// StartReturn implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) StartReturn(ctx context.Context, req *shipv1.StartReturnRequest) (*shipv1.StartReturnResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.StartReturnResponse, error) {
		order, err := parseID("order_id", req.GetOrderId())
		if err != nil {
			return nil, err
		}
		var amount *decimal.Decimal
		if req.ExpectedAmount != nil {
			d, err := decimal.NewFromString(req.GetExpectedAmount())
			if err != nil {
				return nil, fmt.Errorf("%w: expected_amount", ErrInvalid)
			}
			amount = &d
		}
		r, err := pc.StartReturn(ctx, sc, order, req.GetItem(), amount)
		if err != nil {
			return nil, err
		}
		return &shipv1.StartReturnResponse{Return: returnToProto(r, pc)}, nil
	})
}

// DecideReturn implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) DecideReturn(ctx context.Context, req *shipv1.DecideReturnRequest) (*shipv1.DecideReturnResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.DecideReturnResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		tx, err := parseOptionalID("transaction_id", req.TransactionId)
		if err != nil {
			return nil, err
		}
		r, err := pc.DecideReturn(ctx, sc, id, ReturnAction(protoconv.Short(req.GetAction())), tx)
		if err != nil {
			return nil, err
		}
		return &shipv1.DecideReturnResponse{Return: returnToProto(r, pc)}, nil
	})
}

// ListRefundCandidates implements shipmentsv1connect.ShipmentServiceHandler.
func (s *RPCServer) ListRefundCandidates(ctx context.Context, req *shipv1.ListRefundCandidatesRequest) (*shipv1.ListRefundCandidatesResponse, error) {
	return callPurchases(ctx, s.srv, func(sc scope.Scope, pc PurchaseUseCases) (*shipv1.ListRefundCandidatesResponse, error) {
		id, err := parseID("id", req.GetId())
		if err != nil {
			return nil, err
		}
		list, err := pc.RefundCandidates(ctx, sc, id)
		if err != nil {
			return nil, err
		}
		out := &shipv1.ListRefundCandidatesResponse{Items: make([]*shipv1.RefundCandidate, len(list))}
		for i, b := range list {
			out.Items[i] = &shipv1.RefundCandidate{TransactionId: b.ID.String(), BookingDate: dayOf(b.BookingDate),
				Amount: moneyOf(b.Amount, b.Currency), Currency: b.Currency, Name: b.Name, AccountName: b.AccountName}
		}
		return out, nil
	})
}
