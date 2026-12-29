package budget

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/budget/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope, at *time.Time) (Overview, error)
	SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error)
	CreateEnvelope(ctx context.Context, sc scope.Scope, in EnvelopeInput) (EnvelopeStatus, error)
	UpdateEnvelope(ctx context.Context, sc scope.Scope, id uuid.UUID, in EnvelopeUpdate) (EnvelopeStatus, error)
	DeleteEnvelope(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	CreatePot(ctx context.Context, sc scope.Scope, in PotInput) (PotStatus, error)
	UpdatePot(ctx context.Context, sc scope.Scope, id uuid.UUID, in PotUpdate) (PotStatus, error)
	DeletePot(ctx context.Context, sc scope.Scope, id uuid.UUID) error
	AddMove(ctx context.Context, sc scope.Scope, potID uuid.UUID, in MoveInput) (Move, error)
	DeleteMove(ctx context.Context, sc scope.Scope, potID, moveID uuid.UUID) error
	SaveAllowance(ctx context.Context, sc scope.Scope, a Allowance) (AllowanceStatus, error)
	DeleteAllowance(ctx context.Context, sc scope.Scope) error
	RequestCheck(ctx context.Context, sc scope.Scope) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the budget routes under /api on mux behind mw plus a body limit.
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
	case errors.Is(err, ErrConflict):
		return p(http.StatusConflict, "conflict", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func datePtr(t *time.Time) *openapi_types.Date {
	if t == nil {
		return nil
	}
	d := date(*t)
	return &d
}

func fromDate(d *openapi_types.Date) *time.Time {
	if d == nil {
		return nil
	}
	t := civil(d.Time)
	return &t
}

func money(d decimal.Decimal) string { return d.StringFixed(2) }

func moneyPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := money(*d)
	return &s
}

func person(sc scope.Scope, id *uuid.UUID) *api.Person {
	if id == nil {
		return nil
	}
	p := api.Person(personOf(sc, id))
	return &p
}

func settingsToAPI(sc scope.Scope, s Settings) api.Settings {
	return api.Settings{PeriodMode: api.PeriodMode(s.Mode), AnchorDay: s.AnchorDay, PaydayPerson: person(sc, s.PaydayPerson),
		LearnedOn: datePtr(s.LearnedOn), Saved: s.Saved}
}

func envelopeToAPI(sc scope.Scope, e EnvelopeStatus) api.Envelope {
	return api.Envelope{Id: e.ID, CategoryKey: e.CategoryKey, Amount: money(e.Amount), Rollover: e.Rollover,
		Source: api.Source(e.Source), IsShared: e.Visibility == scope.Household, IsMine: e.OwnerID == sc.UserID,
		Carry: money(e.Carry), Limit: money(e.Limit), Spent: money(e.Spent), Remaining: money(e.Remaining),
		Percent: e.Percent, Level: api.Level(e.Level)}
}

func moveToAPI(sc scope.Scope, m Move) api.Move {
	return api.Move{Id: m.ID, Day: date(m.Day), Amount: money(m.Amount), Note: m.Note, IsMine: m.OwnerID == sc.UserID}
}

func potToAPI(sc scope.Scope, p PotStatus) api.Pot {
	out := api.Pot{Id: p.ID, Name: p.Name, Target: money(p.Target), TargetDate: datePtr(p.TargetDate), Monthly: moneyPtr(p.Monthly),
		AccountId: p.AccountID, IsShared: p.Visibility == scope.Household, IsMine: p.OwnerID == sc.UserID, Archived: p.Archived,
		SavedKnown: p.SavedKnown, Saved: money(p.Saved), Progress: p.Progress, MonthlyNeed: money(p.MonthlyNeed),
		MonthsLeft: p.MonthsLeft, Done: p.Done, Moves: make([]api.Move, 0, len(p.Moves))}
	if p.AccountName != "" {
		n := p.AccountName
		out.AccountName = &n
	}
	for _, m := range p.Moves {
		out.Moves = append(out.Moves, moveToAPI(sc, m))
	}
	return out
}

func allowanceToAPI(a AllowanceStatus) api.Allowance {
	ids := a.AccountIDs
	if ids == nil {
		ids = []uuid.UUID{}
	}
	return api.Allowance{Amount: money(a.Amount), AccountIds: ids, ShareTotal: a.ShareTotal, Spent: money(a.Spent),
		Remaining: money(a.Remaining), Percent: a.Percent, Level: api.Level(a.Level)}
}

func overviewToAPI(sc scope.Scope, o Overview) api.Overview {
	p := periodOf(o)
	out := api.Overview{Settings: settingsToAPI(sc, o.Settings), Today: date(o.Today),
		Period: api.Period{Start: date(p.Start), End: date(p.End), LastDay: date(p.LastDay), Days: p.Days,
			DaysLeft: p.DaysLeft, PrevDate: date(p.PrevDate), NextDate: date(p.NextDate)},
		Envelopes: make([]api.Envelope, 0, len(o.Envelopes)), Pots: make([]api.Pot, 0, len(o.Pots)),
		Accounts: make([]api.Account, 0, len(o.Accounts)),
		Totals:   api.Totals{Budgeted: money(o.Budgeted), Spent: money(o.Spent), MonthlyNeed: money(o.MonthlyNeed)}}
	for _, e := range o.Envelopes {
		out.Envelopes = append(out.Envelopes, envelopeToAPI(sc, e))
	}
	for _, pt := range o.Pots {
		out.Pots = append(out.Pots, potToAPI(sc, pt))
	}
	for _, a := range o.Accounts {
		out.Accounts = append(out.Accounts, api.Account{Id: a.ID, Name: a.Name, Kind: a.Kind, IsShared: a.Shared,
			IsMine: a.OwnerID == sc.UserID})
	}
	if o.Allowance != nil {
		a := allowanceToAPI(*o.Allowance)
		out.Allowance = &a
	}
	if s := o.Partner; s != nil {
		pct, lvl := usage(s.Spent, s.Amount)
		out.PartnerAllowance = &api.PartnerAllowance{Amount: money(s.Amount), Spent: money(s.Spent), Percent: pct,
			Level: api.Level(lvl), PeriodStart: date(s.PeriodStart), PeriodEnd: date(s.PeriodEnd), UpdatedAt: s.UpdatedAt}
	}
	return out
}

// GetBudgetOverview implements api.StrictServerInterface.
func (s *Server) GetBudgetOverview(ctx context.Context, req api.GetBudgetOverviewRequestObject) (api.GetBudgetOverviewResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc, fromDate(req.Params.Date)); err == nil {
			return api.GetBudgetOverview200JSONResponse(overviewToAPI(sc, o)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetBudgetOverviewdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveBudgetSettings implements api.StrictServerInterface.
func (s *Server) SaveBudgetSettings(ctx context.Context, req api.SaveBudgetSettingsRequestObject) (api.SaveBudgetSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		in := SettingsInput{Mode: string(req.Body.PeriodMode), AnchorDay: req.Body.AnchorDay}
		if req.Body.PaydayPerson != nil {
			in.PaydayPerson = string(*req.Body.PaydayPerson)
		}
		var out Settings
		if out, err = s.uc.SaveSettings(ctx, sc, in); err == nil {
			return api.SaveBudgetSettings200JSONResponse(settingsToAPI(sc, out)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveBudgetSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateBudgetEnvelope implements api.StrictServerInterface.
func (s *Server) CreateBudgetEnvelope(ctx context.Context, req api.CreateBudgetEnvelopeRequestObject) (api.CreateBudgetEnvelopeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var amount decimal.Decimal
	if err == nil {
		amount, err = parseAmount(req.Body.Amount)
	}
	if err == nil {
		b := req.Body
		var e EnvelopeStatus
		if e, err = s.uc.CreateEnvelope(ctx, sc, EnvelopeInput{CategoryKey: b.CategoryKey, Amount: amount, Rollover: b.Rollover,
			Source: string(b.Source), Shared: b.IsShared}); err == nil {
			return api.CreateBudgetEnvelope201JSONResponse(envelopeToAPI(sc, e)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateBudgetEnvelopedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateBudgetEnvelope implements api.StrictServerInterface.
func (s *Server) UpdateBudgetEnvelope(ctx context.Context, req api.UpdateBudgetEnvelopeRequestObject) (api.UpdateBudgetEnvelopeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var amount decimal.Decimal
	if err == nil {
		amount, err = parseAmount(req.Body.Amount)
	}
	if err == nil {
		var e EnvelopeStatus
		if e, err = s.uc.UpdateEnvelope(ctx, sc, req.Id, EnvelopeUpdate{Amount: amount, Rollover: req.Body.Rollover,
			Source: string(req.Body.Source)}); err == nil {
			return api.UpdateBudgetEnvelope200JSONResponse(envelopeToAPI(sc, e)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateBudgetEnvelopedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteBudgetEnvelope implements api.StrictServerInterface.
func (s *Server) DeleteBudgetEnvelope(ctx context.Context, req api.DeleteBudgetEnvelopeRequestObject) (api.DeleteBudgetEnvelopeResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteEnvelope(ctx, sc, req.Id); err == nil {
			return api.DeleteBudgetEnvelope204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteBudgetEnvelopedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CreateBudgetPot implements api.StrictServerInterface.
func (s *Server) CreateBudgetPot(ctx context.Context, req api.CreateBudgetPotRequestObject) (api.CreateBudgetPotResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var in PotInput
	if err == nil {
		b := req.Body
		in, err = potInput(b.Name, b.Target, b.Monthly, fromDate(b.TargetDate), b.AccountId, b.IsShared)
	}
	if err == nil {
		var p PotStatus
		if p, err = s.uc.CreatePot(ctx, sc, in); err == nil {
			return api.CreateBudgetPot201JSONResponse(potToAPI(sc, p)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CreateBudgetPotdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UpdateBudgetPot implements api.StrictServerInterface.
func (s *Server) UpdateBudgetPot(ctx context.Context, req api.UpdateBudgetPotRequestObject) (api.UpdateBudgetPotResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var in PotUpdate
	if err == nil {
		b := req.Body
		in, err = potUpdate(b.Name, b.Target, b.Monthly, fromDate(b.TargetDate), b.AccountId, b.Archived)
	}
	if err == nil {
		var p PotStatus
		if p, err = s.uc.UpdatePot(ctx, sc, req.Id, in); err == nil {
			return api.UpdateBudgetPot200JSONResponse(potToAPI(sc, p)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UpdateBudgetPotdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteBudgetPot implements api.StrictServerInterface.
func (s *Server) DeleteBudgetPot(ctx context.Context, req api.DeleteBudgetPotRequestObject) (api.DeleteBudgetPotResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeletePot(ctx, sc, req.Id); err == nil {
			return api.DeleteBudgetPot204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteBudgetPotdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// AddBudgetPotMove implements api.StrictServerInterface.
func (s *Server) AddBudgetPotMove(ctx context.Context, req api.AddBudgetPotMoveRequestObject) (api.AddBudgetPotMoveResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var in MoveInput
	if err == nil {
		in, err = moveInput(req.Body.Amount, req.Body.Note, fromDate(req.Body.Day))
	}
	if err == nil {
		var m Move
		if m, err = s.uc.AddMove(ctx, sc, req.Id, in); err == nil {
			return api.AddBudgetPotMove201JSONResponse(moveToAPI(sc, m)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.AddBudgetPotMovedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteBudgetPotMove implements api.StrictServerInterface.
func (s *Server) DeleteBudgetPotMove(ctx context.Context, req api.DeleteBudgetPotMoveRequestObject) (api.DeleteBudgetPotMoveResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteMove(ctx, sc, req.Id, req.MoveId); err == nil {
			return api.DeleteBudgetPotMove204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteBudgetPotMovedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SaveBudgetAllowance implements api.StrictServerInterface.
func (s *Server) SaveBudgetAllowance(ctx context.Context, req api.SaveBudgetAllowanceRequestObject) (api.SaveBudgetAllowanceResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	var a Allowance
	if err == nil {
		a = Allowance{AccountIDs: req.Body.AccountIds, ShareTotal: req.Body.ShareTotal}
		a.Amount, err = parseAmount(req.Body.Amount)
	}
	if err == nil {
		var st AllowanceStatus
		if st, err = s.uc.SaveAllowance(ctx, sc, a); err == nil {
			return api.SaveBudgetAllowance200JSONResponse(allowanceToAPI(st)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SaveBudgetAllowancedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// DeleteBudgetAllowance implements api.StrictServerInterface.
func (s *Server) DeleteBudgetAllowance(ctx context.Context, _ api.DeleteBudgetAllowanceRequestObject) (api.DeleteBudgetAllowanceResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.DeleteAllowance(ctx, sc); err == nil {
			return api.DeleteBudgetAllowance204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.DeleteBudgetAllowancedefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckBudget implements api.StrictServerInterface.
func (s *Server) CheckBudget(ctx context.Context, _ api.CheckBudgetRequestObject) (api.CheckBudgetResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestCheck(ctx, sc); err == nil {
			return api.CheckBudget202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckBudgetdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
