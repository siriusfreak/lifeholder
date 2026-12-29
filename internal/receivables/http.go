package receivables

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope, f ListFilter) (List, error)
	Create(ctx context.Context, sc scope.Scope, in Input) (Receivable, error)
	Update(ctx context.Context, sc scope.Scope, id uuid.UUID, in Input) (Receivable, error)
	Delete(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	SetStatus(ctx context.Context, sc scope.Scope, id uuid.UUID, action string, on *time.Time) (Receivable, error)
	Candidates(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]Candidate, error)
	Settle(ctx context.Context, sc scope.Scope, id uuid.UUID, txIDs []uuid.UUID) (Receivable, error)
	Unsettle(ctx context.Context, sc scope.Scope, id uuid.UUID) (Receivable, error)
	OriginCandidates(ctx context.Context, sc scope.Scope) ([]finport.Booking, error)
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct {
	uc    UseCases
	today func() time.Time
}

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(svc *Service) *Server { return &Server{uc: svc, today: svc.today} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(8 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "forbidden", "only the owner may change it")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	return &openapi_types.Date{Time: *t}
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func amountPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(2)
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s *Server) toAPI(r Receivable, viewer uuid.UUID) api.Receivable {
	out := api.Receivable{Id: r.ID, Kind: api.Kind(r.Kind), Status: api.Status(r.Status), Title: r.Title,
		Counterparty: r.Counterparty, CounterpartyIban: r.CounterpartyIBAN, Reference: r.Reference, Amount: amountPtr(r.Amount),
		Currency: r.Currency, Received: r.Received.StringFixed(2), Outstanding: amountPtr(r.Outstanding()),
		OriginOn: datePtr(r.OriginOn), EventOn: datePtr(r.EventOn), EventEstimated: r.EventEstimated,
		ExpectedBy: datePtr(r.ExpectedBy), ClaimDeadline: datePtr(r.ClaimDeadline), DatesManual: r.DatesManual,
		ClaimedOn: datePtr(r.ClaimedOn), PaidOn: datePtr(r.PaidOn), SettleManual: r.SettleManual, ContractId: r.ContractID,
		Source: api.ReceivableSource(r.Source), Note: r.Note, IsShared: r.Visibility == scope.Household,
		IsMine: r.OwnerID == viewer, Overdue: r.Overdue(s.today()), Links: make([]api.Link, 0, len(r.Links))}
	for _, l := range r.Links {
		x := api.Link{TransactionId: l.TransactionID, Role: api.LinkRole(l.Role), Manual: l.Manual, Seen: l.Seen}
		if l.Seen {
			amt, cur, name, acc := l.Amount.StringFixed(2), l.Currency, l.Name, l.AccountName
			x.Date, x.Amount, x.Currency, x.Name, x.AccountName = datePtr(&l.Date), &amt, &cur, &name, &acc
		}
		out.Links = append(out.Links, x)
	}
	return out
}

func bookingToAPI(b finport.Booking) api.Booking {
	purpose, iban := b.Purpose, b.CounterpartyIBAN
	return api.Booking{Id: b.ID, Date: openapi_types.Date{Time: civil(b.BookingDate)}, Amount: b.Amount.StringFixed(2),
		Currency: b.Currency, Name: b.Name, Purpose: &purpose, Iban: &iban, AccountName: b.AccountName, IsShared: b.Shared}
}

func toInput(b *api.ReceivableInput) (Input, error) {
	in := Input{Kind: string(b.Kind), Title: deref(b.Title), Counterparty: deref(b.Counterparty),
		CounterpartyIBAN: deref(b.CounterpartyIban), Reference: deref(b.Reference), Note: deref(b.Note),
		OriginOn: fromDate(b.OriginOn), EventOn: fromDate(b.EventOn), ExpectedBy: fromDate(b.ExpectedBy),
		ClaimDeadline: fromDate(b.ClaimDeadline), OriginTx: b.OriginTxId}
	if b.IsShared != nil {
		in.Shared = *b.IsShared
	}
	var err error
	in.Amount, err = parseOptionalAmount(b.Amount)
	return in, err
}

// ListReceivables implements api.StrictServerInterface.
func (s *Server) ListReceivables(ctx context.Context, req api.ListReceivablesRequestObject) (api.ListReceivablesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		f := ListFilter{}
		if req.Params.Scope != nil {
			f.Scope = ListScope(*req.Params.Scope)
		}
		if req.Params.Status != nil {
			f.Status = StatusGroup(*req.Params.Status)
		}
		var l List
		if l, err = s.uc.List(ctx, sc, f); err == nil {
			out := api.ReceivableList{Items: make([]api.Receivable, 0, len(l.Items)), Summary: api.Summary{
				Outstanding: l.Summary.Outstanding.StringFixed(2), Expected: l.Summary.Expected,
				UnknownAmount: l.Summary.UnknownCount, Overdue: l.Summary.Overdue, Proposed: l.Summary.Proposed,
				ClaimSoon: l.Summary.ClaimSoon}}
			for _, r := range l.Items {
				out.Items = append(out.Items, s.toAPI(r, sc.UserID))
			}
			return api.ListReceivables200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListReceivablesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateReceivable implements api.StrictServerInterface.
func (s *Server) CreateReceivable(ctx context.Context, req api.CreateReceivableRequestObject) (api.CreateReceivableResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var in Input
		if in, err = toInput(req.Body); err == nil {
			var r Receivable
			if r, err = s.uc.Create(ctx, sc, in); err == nil {
				return api.CreateReceivable201JSONResponse(s.toAPI(r, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateReceivabledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateReceivable implements api.StrictServerInterface.
func (s *Server) UpdateReceivable(ctx context.Context, req api.UpdateReceivableRequestObject) (api.UpdateReceivableResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var in Input
		if in, err = toInput(req.Body); err == nil {
			var r Receivable
			if r, err = s.uc.Update(ctx, sc, req.Id, in); err == nil {
				return api.UpdateReceivable200JSONResponse(s.toAPI(r, sc.UserID)), nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateReceivabledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteReceivable implements api.StrictServerInterface.
func (s *Server) DeleteReceivable(ctx context.Context, req api.DeleteReceivableRequestObject) (api.DeleteReceivableResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Delete(ctx, sc, req.Id); err == nil {
			return api.DeleteReceivable204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteReceivabledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetReceivableStatus implements api.StrictServerInterface.
func (s *Server) SetReceivableStatus(ctx context.Context, req api.SetReceivableStatusRequestObject) (api.SetReceivableStatusResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var r Receivable
		if r, err = s.uc.SetStatus(ctx, sc, req.Id, string(req.Body.Action), fromDate(req.Body.On)); err == nil {
			return api.SetReceivableStatus200JSONResponse(s.toAPI(r, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetReceivableStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListReceivableCandidates implements api.StrictServerInterface.
func (s *Server) ListReceivableCandidates(ctx context.Context, req api.ListReceivableCandidatesRequestObject) (api.ListReceivableCandidatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var cs []Candidate
		if cs, err = s.uc.Candidates(ctx, sc, req.Id); err == nil {
			out := make([]api.Candidate, 0, len(cs))
			for _, c := range cs {
				out = append(out, api.Candidate{Booking: bookingToAPI(c.Booking), Evidence: c.Evidence, Fits: c.Fits})
			}
			return api.ListReceivableCandidates200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListReceivableCandidatesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SettleReceivable implements api.StrictServerInterface.
func (s *Server) SettleReceivable(ctx context.Context, req api.SettleReceivableRequestObject) (api.SettleReceivableResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		var r Receivable
		if r, err = s.uc.Settle(ctx, sc, req.Id, req.Body.TransactionIds); err == nil {
			return api.SettleReceivable200JSONResponse(s.toAPI(r, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SettleReceivabledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UnsettleReceivable implements api.StrictServerInterface.
func (s *Server) UnsettleReceivable(ctx context.Context, req api.UnsettleReceivableRequestObject) (api.UnsettleReceivableResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r Receivable
		if r, err = s.uc.Unsettle(ctx, sc, req.Id); err == nil {
			return api.UnsettleReceivable200JSONResponse(s.toAPI(r, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UnsettleReceivabledefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// ListReceivableOrigins implements api.StrictServerInterface.
func (s *Server) ListReceivableOrigins(ctx context.Context, _ api.ListReceivableOriginsRequestObject) (api.ListReceivableOriginsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var bs []finport.Booking
		if bs, err = s.uc.OriginCandidates(ctx, sc); err == nil {
			out := make([]api.Booking, 0, len(bs))
			for _, b := range bs {
				out = append(out, bookingToAPI(b))
			}
			return api.ListReceivableOrigins200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListReceivableOriginsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckReceivables implements api.StrictServerInterface.
func (s *Server) CheckReceivables(ctx context.Context, _ api.CheckReceivablesRequestObject) (api.CheckReceivablesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckReceivables202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckReceivablesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
