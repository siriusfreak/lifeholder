package invest

import (
	"context"
	"fmt"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CreateTransfer implements api.StrictServerInterface.
func (s *Server) CreateTransfer(ctx context.Context, req api.CreateTransferRequestObject) (api.CreateTransferResponseObject, error) {
	fail := func(err error) (api.CreateTransferResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CreateTransferdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	lots, err := lotInputsAPI(b.Lots)
	if err != nil {
		return fail(err)
	}
	e, err := s.uc.CreateTransfer(ctx, sc, TransferInput{AccountID: b.AccountId, ISIN: b.Isin, Name: deref(b.Name),
		ReceivedOn: b.ReceivedOn.Time, From: deref(b.From), Lots: lots})
	if err != nil {
		return fail(err)
	}
	return api.CreateTransfer201JSONResponse(transferAPI(e, sc)), nil
}

// GetTransfer implements api.StrictServerInterface.
func (s *Server) GetTransfer(ctx context.Context, req api.GetTransferRequestObject) (api.GetTransferResponseObject, error) {
	fail := func(err error) (api.GetTransferResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetTransferdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	e, err := s.uc.Transfer(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.GetTransfer200JSONResponse(transferAPI(e, sc)), nil
}

// SetTransferLots implements api.StrictServerInterface.
func (s *Server) SetTransferLots(ctx context.Context, req api.SetTransferLotsRequestObject) (api.SetTransferLotsResponseObject, error) {
	fail := func(err error) (api.SetTransferLotsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SetTransferLotsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	lots, err := lotInputsAPI(req.Body.Lots)
	if err != nil {
		return fail(err)
	}
	e, err := s.uc.SetTransferLots(ctx, sc, req.Id, lots)
	if err != nil {
		return fail(err)
	}
	return api.SetTransferLots200JSONResponse(transferAPI(e, sc)), nil
}

// DeleteTransferLots implements api.StrictServerInterface.
func (s *Server) DeleteTransferLots(ctx context.Context, req api.DeleteTransferLotsRequestObject) (api.DeleteTransferLotsResponseObject, error) {
	fail := func(err error) (api.DeleteTransferLotsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.DeleteTransferLotsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	deleted, err := s.uc.DeleteTransferLots(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.DeleteTransferLots200JSONResponse{TransferDeleted: deleted}, nil
}

func lotInputsAPI(in []api.LotInput) ([]LotInput, error) {
	fs := make([]lotFields, len(in))
	for i, l := range in {
		fs[i] = lotFields{AcquiredOn: l.AcquiredOn.Time, Quantity: l.Quantity, Price: l.Price, Total: l.Total, Fees: l.Fees,
			FXRate: l.FxRate, CostEUR: l.CostEur, Currency: l.Currency, Note: l.Note, PayslipID: l.PayslipId,
			UnknownCost: l.UnknownCost != nil && *l.UnknownCost}
	}
	return lotInputs(fs)
}

func decString(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	v := d.String()
	return &v
}

func lotsSummaryAPI(sm *lotsSummary) *api.LotsSummary {
	if sm == nil {
		return nil
	}
	return &api.LotsSummary{Count: sm.Count, CostEur: money(sm.CostEUR), UnknownQuantity: sm.UnknownQuantity.String(),
		FirstAcquiredOn: openapi_types.Date{Time: sm.FirstAcquiredOn}, LastAcquiredOn: openapi_types.Date{Time: sm.LastAcquired}}
}

// transferAPI is viewTransfer in REST's shape.
func transferAPI(e Event, sc scope.Scope) api.Transfer {
	v := viewTransfer(e, sc)
	out := api.Transfer{Event: eventAPI(e, sc), Lots: make([]api.TransferLot, len(v.Lots)), Editable: v.Editable, Manual: v.Manual,
		Currencies: v.Currencies, Internal: v.Internal}
	if v.FromPlan {
		plan := true
		out.FromPlan = &plan
	}
	for i, l := range v.Lots {
		tl := api.TransferLot{Id: l.ID, AcquiredOn: openapi_types.Date{Time: l.AcquiredOn}, Quantity: l.Quantity.String(),
			CostKnown: l.CostKnown, Currency: l.Currency, Price: decString(l.Price), Total: decString(l.Total),
			Fees: l.Fees.StringFixed(2), FxRate: l.FXRate.String(), Note: l.Note, Inherited: l.Inherited, SourcePayslipId: l.SourcePayslip}
		if l.Origin != "" {
			src := api.TransferLotOriginSource(l.Origin)
			tl.OriginSource = &src
		}
		if l.CostKnown {
			c := money(l.CostEUR)
			tl.CostEur = &c
		}
		out.Lots[i] = tl
	}
	return out
}

// openLotsAPI is viewOpenLots in REST's shape.
func openLotsAPI(p Position, now time.Time, mine bool) []api.OpenLot {
	vs := viewOpenLots(p, now, mine)
	out := make([]api.OpenLot, len(vs))
	for i, l := range vs {
		out[i] = api.OpenLot{EventId: l.EventID, Kind: api.OpenLotKind(l.Kind), AcquiredOn: openapi_types.Date{Time: l.Acquired},
			Quantity: l.Quantity.String(), CostSource: api.OpenLotCostSource(l.CostSource), Note: l.Note, HoldingDays: l.HoldingDays,
			Internal: l.Internal, SourceEventId: l.SourceEvent, ReceivedOn: dateAPI(l.Received), CostEur: moneyPtr(l.Cost),
			ValueEur: moneyPtr(l.Value), UnrealizedEur: moneyPtr(l.Unrealized)}
	}
	return out
}
