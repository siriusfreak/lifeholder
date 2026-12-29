package shipments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/shipments/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PurchaseUseCases is what the HTTP layer needs for orders, returns and warranties.
type PurchaseUseCases interface {
	ListPurchases(ctx context.Context, sc scope.Scope, f PurchaseFilter) ([]Purchase, error)
	UpdatePurchase(ctx context.Context, sc scope.Scope, id uuid.UUID, p PurchasePatch) (Purchase, error)
	QueuePurchaseSync(ctx context.Context, sc scope.Scope) error
	Summary(ctx context.Context, sc scope.Scope) (PurchaseSummary, error)
	ListReturns(ctx context.Context, sc scope.Scope, f ReturnFilter) ([]Return, error)
	StartReturn(ctx context.Context, sc scope.Scope, orderID uuid.UUID, item string, amount *decimal.Decimal) (Return, error)
	DecideReturn(ctx context.Context, sc scope.Scope, id uuid.UUID, a ReturnAction, txID *uuid.UUID) (Return, error)
	RefundCandidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]finport.Booking, error)
	// IsOverdue reports whether a return has its «возврат денег не пришёл» to-do due.
	IsOverdue(r Return) bool
	Today() time.Time
}

var _ PurchaseUseCases = (*Service)(nil)

// IsOverdue implements PurchaseUseCases.
func (s *Service) IsOverdue(r Return) bool { return s.overdue(r, s.today()) }

// Today implements PurchaseUseCases (the household's calendar day).
func (s *Service) Today() time.Time { return s.today() }

func purchaseProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, ErrPurchasesOff):
		return p(http.StatusServiceUnavailable, "purchases_off", "orders and returns are not connected")
	case errors.Is(err, ErrNotCredit):
		return p(http.StatusUnprocessableEntity, "not_a_credit", "choose a credit on one of your accounts")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this order")
	}
	return errProblem(err)
}

func (s *Server) purchases() (PurchaseUseCases, error) {
	if s.pc == nil {
		return nil, ErrPurchasesOff
	}
	return s.pc, nil
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := date(*t)
	return &d
}

func decString(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	v := d.StringFixed(2)
	return &v
}

func purchaseToAPI(p Purchase, sc scope.Scope) api.Purchase {
	out := api.Purchase{Id: p.ID, IsMine: p.OwnerID == sc.UserID, Visibility: apicommon.Visibility(p.Visibility),
		Shop: p.Shop, ShopName: p.ShopName(), OrderRef: p.OrderRef, Items: p.Items, Total: decString(p.Total),
		Currency: p.Currency, OrderedOn: datePtr(p.OrderedOn), DeliveredOn: datePtr(p.DeliveredOn),
		Delivery: api.DeliverySource(p.Delivery), ShipmentCount: p.ShipmentCount, GarantieMonths: p.GarantieMonths,
		Hidden: p.Hidden, ExtractionId: p.ExtractionID, DocumentId: p.DocumentID, ReturnId: p.ReturnID}
	if out.Items == nil {
		out.Items = []string{}
	}
	if p.GarantieSource != "" {
		g := api.PurchaseGarantieSource(p.GarantieSource)
		out.GarantieSource = &g
	}
	if p.ReturnStatus != "" {
		st := api.ReturnStatus(p.ReturnStatus)
		out.ReturnStatus = &st
	}
	if w := p.Warranty; w != nil {
		out.Warranty = &api.Warranty{WithdrawalUntil: date(w.WithdrawalUntil), PresumptionUntil: date(w.PresumptionUntil),
			WarrantyUntil: date(w.WarrantyUntil), GarantieUntil: datePtr(w.GarantieUntil)}
	}
	return out
}

func returnToAPI(r Return, pc PurchaseUseCases) api.Return {
	return api.Return{Id: r.ID, OrderId: r.OrderID, ShipmentId: r.ShipmentID, Merchant: r.Merchant, OrderRef: r.OrderRef,
		Item: r.Item, ExpectedAmount: decString(r.ExpectedAmount), Currency: r.Currency, StartedOn: date(r.StartedOn),
		Source: api.ReturnSource(r.Source), StartEmailId: r.StartEmailID, RefundEmailId: r.RefundEmailID,
		RefundAnnouncedOn: datePtr(r.RefundAnnouncedOn), RefundTransactionId: r.RefundTxID, RefundAmount: decString(r.RefundAmount),
		RefundedOn: datePtr(r.RefundedOn), Status: api.ReturnStatus(r.Status), Manual: r.Manual,
		WaitingDays: r.Waiting(pc.Today()), Overdue: pc.IsOverdue(r)}
}

// ListPurchases implements api.StrictServerInterface.
func (s *Server) ListPurchases(ctx context.Context, req api.ListPurchasesRequestObject) (api.ListPurchasesResponseObject, error) {
	fail := func(err error) (api.ListPurchasesResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.ListPurchasesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	f := PurchasesActive
	if req.Params.Filter != nil {
		f = PurchaseFilter(*req.Params.Filter)
	}
	list, err := pc.ListPurchases(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListPurchases200JSONResponse{Items: make([]api.Purchase, len(list))}
	for i, p := range list {
		out.Items[i] = purchaseToAPI(p, sc)
	}
	return out, nil
}

// PurchaseSummary implements api.StrictServerInterface.
func (s *Server) PurchaseSummary(ctx context.Context, _ api.PurchaseSummaryRequestObject) (api.PurchaseSummaryResponseObject, error) {
	fail := func(err error) (api.PurchaseSummaryResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.PurchaseSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	sum, err := pc.Summary(ctx, sc)
	if err != nil {
		return fail(err)
	}
	out := api.PurchaseSummary200JSONResponse{Awaiting: sum.Awaiting, Announced: sum.Announced, Overdue: sum.Overdue,
		Expected: sum.Expected.StringFixed(2), Covered: sum.Covered, Returns: make([]api.Return, len(sum.Returns)),
		Ending: make([]api.EndingSoon, len(sum.Ending))}
	for i, r := range sum.Returns {
		out.Returns[i] = returnToAPI(r, pc)
	}
	for i, e := range sum.Ending {
		out.Ending[i] = api.EndingSoon{PurchaseId: e.PurchaseID, Title: e.Title, Shop: e.Shop, Kind: api.EndingSoonKind(e.Kind),
			Date: date(e.Date)}
	}
	return out, nil
}

// CheckPurchases implements api.StrictServerInterface.
func (s *Server) CheckPurchases(ctx context.Context, _ api.CheckPurchasesRequestObject) (api.CheckPurchasesResponseObject, error) {
	fail := func(err error) (api.CheckPurchasesResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.CheckPurchasesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	if err := pc.QueuePurchaseSync(ctx, sc); err != nil {
		return fail(err)
	}
	return api.CheckPurchases202Response{}, nil
}

// UpdatePurchase implements api.StrictServerInterface.
func (s *Server) UpdatePurchase(ctx context.Context, req api.UpdatePurchaseRequestObject) (api.UpdatePurchaseResponseObject, error) {
	fail := func(err error) (api.UpdatePurchaseResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.UpdatePurchasedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	var p PurchasePatch
	if b := req.Body; b != nil {
		p.Hidden, p.GarantieMonths = b.Hidden, b.GarantieMonths
		if b.DeliveredOn != nil {
			d := b.DeliveredOn.Time
			p.DeliveredOn = &d
		}
		p.ClearDelivered = b.ResetDeliveredOn != nil && *b.ResetDeliveredOn
		if p.ClearDelivered && p.DeliveredOn != nil {
			return fail(fmt.Errorf("%w: delivered_on and reset_delivered_on together", ErrInvalid))
		}
	}
	out, err := pc.UpdatePurchase(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdatePurchase200JSONResponse(purchaseToAPI(out, sc)), nil
}

// ListReturns implements api.StrictServerInterface.
func (s *Server) ListReturns(ctx context.Context, req api.ListReturnsRequestObject) (api.ListReturnsResponseObject, error) {
	fail := func(err error) (api.ListReturnsResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.ListReturnsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	f := ReturnsCurrent
	if req.Params.Filter != nil {
		f = ReturnFilter(*req.Params.Filter)
	}
	list, err := pc.ListReturns(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListReturns200JSONResponse{Items: make([]api.Return, len(list))}
	for i, r := range list {
		out.Items[i] = returnToAPI(r, pc)
	}
	return out, nil
}

// StartReturn implements api.StrictServerInterface.
func (s *Server) StartReturn(ctx context.Context, req api.StartReturnRequestObject) (api.StartReturnResponseObject, error) {
	fail := func(err error) (api.StartReturnResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.StartReturndefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	var amount *decimal.Decimal
	if req.Body.ExpectedAmount != nil {
		d, err := decimal.NewFromString(*req.Body.ExpectedAmount)
		if err != nil {
			return fail(fmt.Errorf("%w: expected_amount", ErrInvalid))
		}
		amount = &d
	}
	r, err := pc.StartReturn(ctx, sc, req.Body.OrderId, deref(req.Body.Item), amount)
	if err != nil {
		return fail(err)
	}
	return api.StartReturn201JSONResponse(returnToAPI(r, pc)), nil
}

// DecideReturn implements api.StrictServerInterface.
func (s *Server) DecideReturn(ctx context.Context, req api.DecideReturnRequestObject) (api.DecideReturnResponseObject, error) {
	fail := func(err error) (api.DecideReturnResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.DecideReturndefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	if req.Body == nil {
		return fail(fmt.Errorf("%w: body", ErrInvalid))
	}
	r, err := pc.DecideReturn(ctx, sc, req.Id, ReturnAction(req.Body.Action), req.Body.TransactionId)
	if err != nil {
		return fail(err)
	}
	return api.DecideReturn200JSONResponse(returnToAPI(r, pc)), nil
}

// RefundCandidates implements api.StrictServerInterface.
func (s *Server) RefundCandidates(ctx context.Context, req api.RefundCandidatesRequestObject) (api.RefundCandidatesResponseObject, error) {
	fail := func(err error) (api.RefundCandidatesResponseObject, error) {
		if pr, ok := purchaseProblem(err); ok {
			return api.RefundCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	pc, err := s.purchases()
	if err != nil {
		return fail(err)
	}
	list, err := pc.RefundCandidates(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	out := make(api.RefundCandidates200JSONResponse, len(list))
	for i, b := range list {
		out[i] = api.RefundCandidate{TransactionId: b.ID, BookingDate: date(b.BookingDate), Amount: b.Amount.StringFixed(2),
			Currency: b.Currency, Name: b.Name, AccountName: b.AccountName}
	}
	return out, nil
}
