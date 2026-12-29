package invest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	ListAccounts(ctx context.Context, sc scope.Scope, ls ListScope) ([]Account, error)
	CreateAccount(ctx context.Context, sc scope.Scope, in CreateAccountInput) (Account, bool, error)
	UpdateAccount(ctx context.Context, sc scope.Scope, id uuid.UUID, p AccountPatch) (Account, error)
	SetExemption(ctx context.Context, sc scope.Scope, accountID uuid.UUID, year int, amount decimal.Decimal, joint bool) error
	Positions(ctx context.Context, sc scope.Scope, ls ListScope, account *uuid.UUID) ([]Position, error)
	Events(ctx context.Context, sc scope.Scope, f EventFilter) (EventPage, error)
	Income(ctx context.Context, sc scope.Scope, ls ListScope, year int) (IncomeReport, error)
	Summary(ctx context.Context, sc scope.Scope, ls ListScope, year int) (Summary, error)
	Years(ctx context.Context, sc scope.Scope, ls ListScope) (YearsReport, error)
	Imports(ctx context.Context, sc scope.Scope, ls ListScope) ([]Import, error)
	ImportTRCSV(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error)
	ImportPDF(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error)
	ImportEquatePlusCSV(ctx context.Context, sc scope.Scope, f ImportFile) (Import, error)
	IBKRConnections(ctx context.Context, sc scope.Scope) ([]IBKRConnection, error)
	AddIBKR(ctx context.Context, sc scope.Scope, label, token, queryID string) (IBKRConnection, error)
	UpdateIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID, p IBKRPatch) (IBKRConnection, error)
	DeleteIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SyncIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) (Import, error)
	BackfillIBKR(ctx context.Context, sc scope.Scope, id uuid.UUID) (Import, error)
	SyncAllIBKR(ctx context.Context, sc scope.Scope) ([]Import, error)
	BackfillAllIBKR(ctx context.Context, sc scope.Scope) ([]Import, error)
	ClassifyInstrument(ctx context.Context, sc scope.Scope, id uuid.UUID, kind InstrumentKind, cat FundCategory) (Instrument, error)
	SetPrice(ctx context.Context, sc scope.Scope, id uuid.UUID, asOf time.Time, price decimal.Decimal) error
	ConfirmTaxStatement(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	Transfer(ctx context.Context, sc scope.Scope, id uuid.UUID) (Event, error)
	SetTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID, lots []LotInput) (Event, error)
	DeleteTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID) (bool, error)
	CreateTransfer(ctx context.Context, sc scope.Scope, in TransferInput) (Event, error)
	SuggestTransferLots(ctx context.Context, sc scope.Scope, id uuid.UUID) (LotSuggestions, error)
}

// Server implements the generated strict server.
type Server struct {
	uc       UseCases
	now      func() time.Time
	maxFile  int64
	schedule string
	uploads  *UploadStore // nil: broker file uploads for the RPCs are not configured (no sealer)
}

var _ api.StrictServerInterface = (*Server)(nil)

// MaxImportBytes bounds an uploaded broker file (a year of TR CSV is well below 1 MB; PDFs a few MB).
const MaxImportBytes = 20 << 20

// NewServer builds the HTTP adapter; schedule is the daily sync time shown in Settings.
func NewServer(uc UseCases, now func() time.Time, schedule string) *Server {
	return &Server{uc: uc, now: now, maxFile: MaxImportBytes, schedule: schedule}
}

// Mount registers the invest routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(srv.maxFile + 1<<20)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
	mux.Handle("POST "+UploadPath, mw.Append(httpx.MaxBody(srv.maxFile+1<<20)).Then(srv.uploadHandler(logger)))
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

// errProblem maps domain errors to problems with stable codes the UI translates (error.<code>).
func errProblem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrNoIBKR):
		return p(http.StatusNotFound, "ibkr_not_connected", "connect IBKR first")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this")
	case errors.Is(err, ErrTooLarge), errors.As(err, &tooLarge):
		return p(http.StatusRequestEntityTooLarge, "too_large", "file too large")
	case errors.Is(err, ErrBadFile):
		return p(http.StatusUnprocessableEntity, "bad_broker_file", "not a supported broker export")
	case errors.Is(err, ErrNoSealer), errors.Is(err, ErrNoDocument), errors.Is(err, ErrBrokerOff):
		return p(http.StatusServiceUnavailable, "not_configured", "this import is not configured on the server")
	case errors.Is(err, ErrLotsQuantity):
		return p(http.StatusUnprocessableEntity, "lots_quantity_mismatch", err.Error())
	case errors.Is(err, ErrLotsBelowSold):
		return p(http.StatusUnprocessableEntity, "lots_below_sold", err.Error())
	case errors.Is(err, ErrInternalTransfer):
		return p(http.StatusConflict, "internal_transfer", "the lots follow the sending IBKR account")
	case errors.Is(err, ErrTooManyConnections):
		return p(http.StatusConflict, "too_many_connections", "too many IBKR connections")
	case errors.Is(err, ErrVestDate):
		return p(http.StatusUnprocessableEntity, "vest_date_required", err.Error())
	case errors.Is(err, ErrVestUnmatched):
		return p(http.StatusUnprocessableEntity, "vest_unmatched", err.Error())
	case errors.Is(err, ErrVestBooked):
		pr := apicommon.NewProblem(http.StatusConflict, "vest_already_booked", err.Error())
		var vb *VestBookedError
		if errors.As(err, &vb) {
			// The file that booked it, for «этот вестинг уже учтён из файла …».
			pr = pr.WithErrors(apicommon.FieldError{Field: "file", Message: vb.Filename})
		}
		return problemResponse{http.StatusConflict, pr}, true
	case errors.Is(err, ErrInvalid), errors.Is(err, ErrBadCursor):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

// ErrTooLarge is returned for an upload above MaxImportBytes.
var ErrTooLarge = errors.New("invest: file too large")

func listScope(p *api.ListScope) (ListScope, error) {
	if p == nil {
		return ListAll, nil
	}
	return listScopeOf(string(*p))
}

func (s *Server) year(p *int) (int, error) { return yearOr(p, s.now()) }

// GetInvestSummary implements api.StrictServerInterface.
func (s *Server) GetInvestSummary(ctx context.Context, req api.GetInvestSummaryRequestObject) (api.GetInvestSummaryResponseObject, error) {
	fail := func(err error) (api.GetInvestSummaryResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetInvestSummarydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	year, err := s.year(req.Params.Year)
	if err != nil {
		return fail(err)
	}
	sum, err := s.uc.Summary(ctx, sc, ls, year)
	if err != nil {
		return fail(err)
	}
	out := api.GetInvestSummary200JSONResponse{
		Year: sum.Year, ValueEur: money(sum.ValueEUR), YearEnd: sum.YearEnd, Positions: sum.Positions, ByBroker: []api.BrokerValue{}, ByAccount: []api.AccountValue{},
		ValuedAtCost: sum.ValuedAtCost,
		DividendsEur: money(sum.DividendsEUR), ForeignTaxPaid: money(sum.ForeignTaxPaid),
		ForeignTaxCreditable: money(sum.ForeignTaxCreditable), RealizedEur: money(sum.RealizedEUR),
		StockLosses: []api.AccountLoss{}, ExemptionOrdered: money(sum.ExemptionOrdered),
		ExemptionUsed: money(sum.ExemptionUsed), ExemptionAllowance: money(sum.ExemptionAllowance),
		ForeignFunds: sum.ForeignFunds, Vorabpauschale: vpAPI(sum.VP), Warnings: nonNil(sum.Warnings),
	}
	for _, b := range sum.ByBroker {
		out.ByBroker = append(out.ByBroker, api.BrokerValue{Broker: api.Broker(b.Broker), ValueEur: money(b.ValueEUR)})
	}
	for _, a := range sum.ByAccount {
		out.ByAccount = append(out.ByAccount, api.AccountValue{Account: accountAPI(a.Account, sc), ValueEur: money(a.ValueEUR),
			Positions: a.Positions})
	}
	for _, l := range sum.StockLosses {
		out.StockLosses = append(out.StockLosses, api.AccountLoss{AccountId: l.AccountID, Label: l.Label,
			Broker: api.Broker(l.Broker), Amount: money(l.Amount)})
	}
	return out, nil
}

// GetInvestYears implements api.StrictServerInterface.
func (s *Server) GetInvestYears(ctx context.Context, req api.GetInvestYearsRequestObject) (api.GetInvestYearsResponseObject, error) {
	fail := func(err error) (api.GetInvestYearsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetInvestYearsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	rep, err := s.uc.Years(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	out := api.GetInvestYears200JSONResponse{Items: make([]api.InvestYear, len(rep.Rows)), Withholding: rep.Withholding}
	for i, r := range rep.Rows {
		out.Items[i] = api.InvestYear{Year: r.Year, Current: r.Current, Bought: money(r.Bought), Sold: money(r.Sold),
			TransfersIn: money(r.Transfers.In), TransfersOut: money(r.Transfers.Out),
			TransfersInCount: r.Transfers.InCount, TransfersOutCount: r.Transfers.OutCount,
			TransfersAtMarket: r.Transfers.AtMarket, TransfersUnpriced: r.Transfers.Unpriced,
			Dividends: money(r.Dividends), ForeignTaxPaid: money(r.ForeignTaxPaid), Realized: money(r.Realized),
			Vorabpauschale: money(r.Vorabpauschale), Withheld: money(r.Withheld), ExemptionUsed: money(r.ExemptionUsed),
			ExemptionAllowance: money(r.ExemptionAllowance), ValueEur: money(r.ValueEUR), CostEur: money(r.CostEUR),
			Positions: r.Positions, AtCost: r.AtCost, Vested: money(r.Vests.Value), VestedCount: r.Vests.Count,
			VestSoldToCover: money(r.Vests.SoldToCover), VestWithheld: money(r.Vests.Withheld)}
	}
	return out, nil
}

// ListBrokerAccounts implements api.StrictServerInterface.
func (s *Server) ListBrokerAccounts(ctx context.Context, req api.ListBrokerAccountsRequestObject) (api.ListBrokerAccountsResponseObject, error) {
	fail := func(err error) (api.ListBrokerAccountsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListBrokerAccountsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	as, err := s.uc.ListAccounts(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	out := api.ListBrokerAccounts200JSONResponse{Items: make([]api.Account, len(as))}
	for i, a := range as {
		out.Items[i] = accountAPI(a, sc)
	}
	return out, nil
}

// CreateBrokerAccount implements api.StrictServerInterface.
func (s *Server) CreateBrokerAccount(ctx context.Context, req api.CreateBrokerAccountRequestObject) (api.CreateBrokerAccountResponseObject, error) {
	fail := func(err error) (api.CreateBrokerAccountResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.CreateBrokerAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	in := CreateAccountInput{Broker: Broker(b.Broker), AccountRef: deref(b.AccountRef), Label: deref(b.Label), Domestic: b.Domestic}
	if b.Visibility != nil {
		in.Visibility = scope.Visibility(*b.Visibility)
	}
	a, created, err := s.uc.CreateAccount(ctx, sc, in)
	if err != nil {
		return fail(err)
	}
	if created {
		return api.CreateBrokerAccount201JSONResponse(accountAPI(a, sc)), nil
	}
	return api.CreateBrokerAccount200JSONResponse(accountAPI(a, sc)), nil
}

// UpdateBrokerAccount implements api.StrictServerInterface.
func (s *Server) UpdateBrokerAccount(ctx context.Context, req api.UpdateBrokerAccountRequestObject) (api.UpdateBrokerAccountResponseObject, error) {
	fail := func(err error) (api.UpdateBrokerAccountResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.UpdateBrokerAccountdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p AccountPatch
	if req.Body != nil {
		p.Label = req.Body.Label
		if req.Body.Visibility != nil {
			v := scope.Visibility(*req.Body.Visibility)
			p.Visibility = &v
		}
	}
	a, err := s.uc.UpdateAccount(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateBrokerAccount200JSONResponse(accountAPI(a, sc)), nil
}

// SetExemptionOrder implements api.StrictServerInterface.
func (s *Server) SetExemptionOrder(ctx context.Context, req api.SetExemptionOrderRequestObject) (api.SetExemptionOrderResponseObject, error) {
	fail := func(err error) (api.SetExemptionOrderResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SetExemptionOrderdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	amount, err := decimalOf("amount", req.Body.Amount)
	if err != nil {
		return fail(err)
	}
	joint := req.Body.Joint != nil && *req.Body.Joint
	if err := s.uc.SetExemption(ctx, sc, req.Id, req.Year, amount, joint); err != nil {
		return fail(err)
	}
	return api.SetExemptionOrder204Response{}, nil
}

// ListPositions implements api.StrictServerInterface.
func (s *Server) ListPositions(ctx context.Context, req api.ListPositionsRequestObject) (api.ListPositionsResponseObject, error) {
	fail := func(err error) (api.ListPositionsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListPositionsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	ps, err := s.uc.Positions(ctx, sc, ls, req.Params.AccountId)
	if err != nil {
		return fail(err)
	}
	out := api.ListPositions200JSONResponse{Items: make([]api.Position, len(ps))}
	for i, p := range ps {
		ap := api.Position{Id: p.ID, AccountId: p.AccountID, Broker: api.Broker(p.Broker), AccountLabel: p.AccountName,
			IsMine: p.OwnerID == sc.UserID, Visibility: apicommon.Visibility(p.Visibility),
			Instrument: instrumentAPI(p.Instrument, sc), Quantity: p.Quantity.String(), CostEur: money(p.CostEUR),
			UnknownCostQuantity: p.UnknownCostQty.String(), ValueEur: money(p.ValueEUR()), Lots: openLotsAPI(p, s.now(), p.OwnerID == sc.UserID),
			LotNotices: lotNoticesAPI(p.LotNotices)}
		if p.PriceEUR != nil {
			v := p.PriceEUR.String()
			ap.PriceEur = &v
		}
		if p.PriceAsOf != nil {
			ap.PriceAsOf = &openapi_types.Date{Time: *p.PriceAsOf}
		}
		if p.PriceSource != "" {
			src := api.PositionPriceSource(p.PriceSource)
			ap.PriceSource = &src
		}
		out.Items[i] = ap
	}
	return out, nil
}

// ListBrokerEvents implements api.StrictServerInterface.
func (s *Server) ListBrokerEvents(ctx context.Context, req api.ListBrokerEventsRequestObject) (api.ListBrokerEventsResponseObject, error) {
	fail := func(err error) (api.ListBrokerEventsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListBrokerEventsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	q := req.Params
	ls, err := listScope(q.Scope)
	if err != nil {
		return fail(err)
	}
	var kind string
	if q.Kind != nil {
		kind = string(*q.Kind)
	}
	var cursor string
	if q.Cursor != nil {
		cursor = *q.Cursor
	}
	limit := 0
	if q.Limit != nil {
		if limit = int(*q.Limit); limit < 1 {
			return fail(fmt.Errorf("%w: limit", ErrInvalid))
		}
	}
	f, err := eventFilter(ls, q.AccountId, kind, q.Year, cursor, limit, s.now())
	if err != nil {
		return fail(err)
	}
	page, err := s.uc.Events(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListBrokerEvents200JSONResponse{Items: make([]api.BrokerEvent, len(page.Items))}
	for i, e := range page.Items {
		out.Items[i] = eventAPI(e, sc)
	}
	if page.NextCursor != "" {
		out.NextCursor = &page.NextCursor
	}
	return out, nil
}

// GetCapitalIncome implements api.StrictServerInterface.
func (s *Server) GetCapitalIncome(ctx context.Context, req api.GetCapitalIncomeRequestObject) (api.GetCapitalIncomeResponseObject, error) {
	fail := func(err error) (api.GetCapitalIncomeResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.GetCapitalIncomedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	year, err := s.year(req.Params.Year)
	if err != nil {
		return fail(err)
	}
	rep, err := s.uc.Income(ctx, sc, ls, year)
	if err != nil {
		return fail(err)
	}
	out := api.GetCapitalIncome200JSONResponse{Year: rep.Year, Accounts: make([]api.AccountIncome, len(rep.Accounts)),
		LossCertificates: lossCertificatesAPI(rep.LossCertificates, sc), Exemption: exemptionPlanAPI(rep.Exemption, sc)}
	for i, r := range rep.Accounts {
		out.Accounts[i] = incomeAPI(r, sc)
	}
	return out, nil
}

// ListImports implements api.StrictServerInterface.
func (s *Server) ListImports(ctx context.Context, req api.ListImportsRequestObject) (api.ListImportsResponseObject, error) {
	fail := func(err error) (api.ListImportsResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ListImportsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	ls, err := listScope(req.Params.Scope)
	if err != nil {
		return fail(err)
	}
	ims, err := s.uc.Imports(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	out := api.ListImports200JSONResponse{Items: make([]api.Import, len(ims))}
	for i, im := range ims {
		out.Items[i] = importAPI(im, sc)
	}
	return out, nil
}

// ImportTradeRepublicCSV implements api.StrictServerInterface.
func (s *Server) ImportTradeRepublicCSV(ctx context.Context, req api.ImportTradeRepublicCSVRequestObject) (api.ImportTradeRepublicCSVResponseObject, error) {
	fail := func(err error) (api.ImportTradeRepublicCSVResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ImportTradeRepublicCSVdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	im, err := s.uc.ImportTRCSV(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	return api.ImportTradeRepublicCSV201JSONResponse(importAPI(im, sc)), nil
}

// ImportEquatePlusCSV implements api.StrictServerInterface.
func (s *Server) ImportEquatePlusCSV(ctx context.Context, req api.ImportEquatePlusCSVRequestObject) (api.ImportEquatePlusCSVResponseObject, error) {
	fail := func(err error) (api.ImportEquatePlusCSVResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ImportEquatePlusCSVdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	im, err := s.uc.ImportEquatePlusCSV(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	return api.ImportEquatePlusCSV201JSONResponse(importAPI(im, sc)), nil
}

// ImportBrokerPDF implements api.StrictServerInterface.
func (s *Server) ImportBrokerPDF(ctx context.Context, req api.ImportBrokerPDFRequestObject) (api.ImportBrokerPDFResponseObject, error) {
	fail := func(err error) (api.ImportBrokerPDFResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ImportBrokerPDFdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f, err := s.readUpload(req.Body)
	if err != nil {
		return fail(err)
	}
	im, err := s.uc.ImportPDF(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	if im.Status == ImportDone {
		// A confirmation of transfer, read and booked at once.
		return api.ImportBrokerPDF201JSONResponse(importAPI(im, sc)), nil
	}
	return api.ImportBrokerPDF202JSONResponse(importAPI(im, sc)), nil
}

// readUpload reads the multipart parts "file" and optional "account_id".
func (s *Server) readUpload(mr *multipart.Reader) (ImportFile, error) {
	var f ImportFile
	if mr == nil {
		return f, fmt.Errorf("%w: multipart body", ErrInvalid)
	}
	gotFile := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return f, errors.Join(ErrInvalid, err)
		}
		switch part.FormName() {
		case "file":
			if gotFile {
				return f, fmt.Errorf("%w: one file per upload", ErrInvalid)
			}
			gotFile = true
			f.Filename = truncate(part.FileName(), 255)
			if f.Data, err = io.ReadAll(io.LimitReader(part, s.maxFile+1)); err != nil {
				return f, err
			}
			if int64(len(f.Data)) > s.maxFile {
				return f, ErrTooLarge
			}
		case "account_id":
			b, err := io.ReadAll(io.LimitReader(part, 64))
			if err != nil {
				return f, err
			}
			id, err := uuid.ParseBytes(b)
			if err != nil {
				return f, fmt.Errorf("%w: account_id", ErrInvalid)
			}
			f.AccountID = &id
		case "skip_rows":
			if f.SkipRows, err = readSkipRows(part); err != nil {
				return f, err
			}
		case "isin", "name", "currency", "broker", "date_order", "date", "tax_paid":
			b, err := io.ReadAll(io.LimitReader(part, 201))
			if err != nil {
				return f, err
			}
			if err := f.setOption(part.FormName(), string(b)); err != nil {
				return f, err
			}
		}
		_ = part.Close()
	}
	if !gotFile || len(f.Data) == 0 {
		return f, fmt.Errorf("%w: file part missing or empty", ErrInvalid)
	}
	return f, nil
}

// ClassifyInstrument implements api.StrictServerInterface.
func (s *Server) ClassifyInstrument(ctx context.Context, req api.ClassifyInstrumentRequestObject) (api.ClassifyInstrumentResponseObject, error) {
	fail := func(err error) (api.ClassifyInstrumentResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ClassifyInstrumentdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	var cat FundCategory
	if req.Body.FundCategory != nil {
		cat = FundCategory(*req.Body.FundCategory)
	}
	in, err := s.uc.ClassifyInstrument(ctx, sc, req.Id, InstrumentKind(req.Body.Kind), cat)
	if err != nil {
		return fail(err)
	}
	return api.ClassifyInstrument200JSONResponse(instrumentAPI(in, sc)), nil
}

// SetInstrumentPrice implements api.StrictServerInterface.
func (s *Server) SetInstrumentPrice(ctx context.Context, req api.SetInstrumentPriceRequestObject) (api.SetInstrumentPriceResponseObject, error) {
	fail := func(err error) (api.SetInstrumentPriceResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.SetInstrumentPricedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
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
	price, err := decimalOf("price", req.Body.PriceEur)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.SetPrice(ctx, sc, req.Id, req.Date.Time, price); err != nil {
		return fail(err)
	}
	return api.SetInstrumentPrice204Response{}, nil
}

// ConfirmTaxStatement implements api.StrictServerInterface.
func (s *Server) ConfirmTaxStatement(ctx context.Context, req api.ConfirmTaxStatementRequestObject) (api.ConfirmTaxStatementResponseObject, error) {
	fail := func(err error) (api.ConfirmTaxStatementResponseObject, error) {
		if pr, ok := errProblem(err); ok {
			return api.ConfirmTaxStatementdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.ConfirmTaxStatement(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.ConfirmTaxStatement204Response{}, nil
}

// ---- mapping ----

func money(d decimal.Decimal) string { return d.StringFixed(2) }

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func accountAPI(a Account, sc scope.Scope) api.Account {
	return api.Account{Id: a.ID, OwnerId: a.OwnerID, IsMine: a.OwnerID == sc.UserID, Visibility: apicommon.Visibility(a.Visibility),
		Broker: api.Broker(a.Broker), AccountRef: a.AccountRef, Label: a.Label, Domestic: a.Domestic,
		BaseCurrency: a.BaseCurrency, LastImportAt: a.LastImportAt, CreatedAt: a.CreatedAt}
}

func instrumentAPI(in Instrument, sc scope.Scope) api.Instrument {
	out := api.Instrument{Id: in.ID, Isin: in.ISIN, Name: in.Name, Kind: api.InstrumentKind(in.Kind),
		Teilfreistellung: in.Teilfreistellung().String(), Confirmed: in.Confirmed, IsMine: in.OwnerID == sc.UserID}
	if in.Symbol != "" {
		sym := in.Symbol
		out.Symbol = &sym
	}
	if in.FundCategory != "" {
		c := api.FundCategory(in.FundCategory)
		out.FundCategory = &c
	}
	return out
}

func eventAPI(e Event, sc scope.Scope) api.BrokerEvent {
	out := api.BrokerEvent{Id: e.ID, AccountId: e.AccountID, IsMine: e.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(e.Visibility), Kind: api.EventKind(e.Kind),
		TradeDate: openapi_types.Date{Time: e.TradeDate}, Currency: e.Currency, Amount: money(e.Amount),
		AmountEur: money(e.AmountEUR), FeeEur: money(e.FeeEUR), TaxEur: money(e.TaxEUR), Source: api.Source(e.Source),
		Description: e.Description}
	if e.Instrument != nil {
		in := instrumentAPI(*e.Instrument, sc)
		out.Instrument = &in
	}
	if !e.Quantity.IsZero() {
		q := e.Quantity.String()
		out.Quantity = &q
	}
	if !e.Price.IsZero() {
		p := e.Price.String()
		out.Price = &p
	}
	x := extrasOf(e)
	out.LotsSummary = lotsSummaryAPI(x.Lots)
	if x.Internal {
		out.InternalTransfer = &api.InternalTransfer{CounterpartEventId: *e.Linked, CounterpartAccountId: *e.LinkedAccount,
			CounterpartLabel: e.LinkedLabel}
	}
	if x.Inferred {
		inferred := true
		out.InferredTransfer = &inferred
	}
	return out
}

func vpAPI(vs []VPDetail) []api.VPDetail {
	out := make([]api.VPDetail, len(vs))
	for i, v := range vs {
		out[i] = api.VPDetail{Isin: v.ISIN, Name: v.Name, Category: api.FundCategory(v.Category), ForYear: v.ForYear,
			Basiszins: v.Basiszins.String(), PriceStart: v.PriceStart.String(), PriceEnd: v.PriceEnd.String(),
			Distribution: v.Distribution.Round(6).String(), PerUnit: v.PerUnit.Round(6).String(), Units: v.Units.String(),
			Amount: money(v.Amount)}
	}
	return out
}

func incomeAPI(r AccountReport, sc scope.Scope) api.AccountIncome {
	in := r.Income
	l := in.Lines
	out := api.AccountIncome{Account: accountAPI(r.Account, sc), Dividends: money(l.Dividends), Interest: money(l.Interest),
		StockGains: money(l.StockGains), StockLosses: money(l.StockLosses), OtherGains: money(l.OtherGains),
		OtherLosses: money(l.OtherLosses), ForeignTaxPaid: money(l.ForeignTaxPaid),
		ForeignTaxCreditable: money(l.ForeignTaxCreditable), Funds: []api.FundLines{},
		WithheldTotal: money(in.Withheld.Total), WithheldKapest: money(in.Withheld.KapESt), WithheldSoli: money(in.Withheld.Soli),
		WithheldKist: money(in.Withheld.KiSt), WithheldSplit: in.Withheld.Split, ExemptionOrder: money(in.ExemptionOrder),
		ExemptionJoint: in.ExemptionJoint, ExemptionUsed: money(in.ExemptionUsed),
		ExemptionUsedEstimated: in.ExemptionUsedEstimated, Realized: money(r.Realized), Fees: money(r.Fees),
		Vorabpauschale: vpAPI(r.VP), Warnings: nonNil(in.Warnings), WithholdingReclaims: reclaimsAPI(in.WithholdingReclaims),
		VpChecks: vpChecksAPI(in.VorabpauschaleChecks)}
	for _, f := range l.Funds {
		out.Funds = append(out.Funds, api.FundLines{Category: api.FundCategory(f.Category), Distributions: money(f.Distributions),
			Vorabpauschale: money(f.Vorabpauschale), SaleResult: money(f.SaleResult), Teilfreistellung: f.Teilfreistellung.String(),
			TaxableAfterExemption: money(f.TaxableAfterExemption)})
	}
	if st := in.Statement; st != nil && r.StatementID != nil {
		out.Statement = &api.TaxStatement{Id: *r.StatementID, CapitalIncome: money(st.CapitalIncome),
			StockGains: money(st.StockGains), StockLosses: money(st.StockLosses), OtherLosses: money(st.OtherLosses),
			ExemptionUsed: money(st.ExemptionUsed), Kapest: money(st.KapESt), Soli: money(st.Soli), Kist: money(st.KiSt),
			ForeignTaxCredited: money(st.ForeignTaxCredited), DocumentId: st.DocumentID, Confirmed: st.Confirmed}
	}
	return out
}

func importAPI(im Import, sc scope.Scope) api.Import {
	out := api.Import{Id: im.ID, IsMine: im.OwnerID == sc.UserID, Visibility: apicommon.Visibility(im.Visibility),
		AccountId: im.AccountID, Source: api.Source(im.Source), Status: api.ImportStatus(im.Status), Filename: im.Filename,
		DocumentId: im.DocumentID, Added: im.Added, Duplicates: im.Duplicates, Skipped: im.Skipped,
		FinishedAt: im.FinishedAt, CreatedAt: im.CreatedAt}
	if im.ErrorCode != "" {
		c := im.ErrorCode
		out.ErrorCode = &c
	}
	if im.Source == SourceIBKR {
		d := detailsAPI(im.Details)
		out.Details = &d
	}
	out.Plan = planDetailsAPI(im.Details)
	return out
}

func detailsAPI(d ImportDetails) api.ImportDetails {
	out := api.ImportDetails{Windows: d.Windows, Unavailable: d.Unavailable, Statements: d.Statements,
		Trades: api.SectionCount(d.Trades), Cash: api.SectionCount(d.Cash), Corporate: api.SectionCount(d.Corporate),
		Positions: d.Positions, Prices: d.Prices, Reconciled: d.Reconciled}
	day := func(s string) *openapi_types.Date {
		t, err := time.Parse(time.DateOnly, s)
		if err != nil {
			return nil
		}
		return &openapi_types.Date{Time: t}
	}
	out.From, out.To = day(d.From), day(d.To)
	if len(d.Accounts) > 0 {
		accts := make([]api.AccountRunDetails, len(d.Accounts))
		for i, a := range d.Accounts {
			accts[i] = api.AccountRunDetails{AccountRef: a.Ref, Statements: a.Statements, From: day(a.From), To: day(a.To),
				Trades: api.SectionCount(a.Trades), Cash: api.SectionCount(a.Cash), Corporate: api.SectionCount(a.Corporate),
				Positions: a.Positions, Prices: a.Prices, Reconciled: a.Reconciled}
		}
		out.Accounts = &accts
	}
	if d.Notice != "" {
		n := d.Notice
		out.Notice = &n
	}
	return out
}
