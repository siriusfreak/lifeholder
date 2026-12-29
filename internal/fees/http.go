package fees

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/fees/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	RequestRun(ctx context.Context, sc scope.Scope) error
	SetItemDismissed(ctx context.Context, sc scope.Scope, id uuid.UUID, dismissed bool) error
	SetHintDismissed(ctx context.Context, sc scope.Scope, id uuid.UUID, dismissed bool) error
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(4 << 10)).Generated()},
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
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func totalFields(t Total) (paid, estimated, claimed string) {
	return t.Paid.StringFixed(2), t.Estimated.StringFixed(2), t.Claimed.StringFixed(2)
}

func categoryToAPI(c CategoryTotal) api.CategoryTotal {
	p, e, cl := totalFields(c.Total)
	return api.CategoryTotal{Kind: api.Kind(c.Kind), Paid: p, Estimated: e, Claimed: cl, Count: c.Count}
}

func itemToAPI(it Item, me uuid.UUID) api.Item {
	out := api.Item{Id: it.ID, Kind: api.Kind(it.Kind), SourceKind: api.ItemSourceKind(it.SourceKind), SourceId: it.SourceID,
		AccountKey: it.AccountKey, AccountLabel: it.AccountLabel, Counterparty: it.Counterparty,
		BookedOn: openapi_types.Date{Time: it.BookedOn}, Amount: it.Amount.StringFixed(2), Estimated: it.Estimated,
		Claimed: it.Claimed, Detail: it.Detail, Dismissed: it.Dismissed, Mine: it.OwnerID == me,
		Shared: it.Visibility == scope.Household}
	if c := it.FX; c != nil {
		fx := api.FXCheck{Currency: c.Currency, Amount: c.Amount.StringFixed(2), EcbRate: c.ECBRate.String(),
			EcbDay: openapi_types.Date{Time: c.ECBDay}}
		if !c.BankRate.IsZero() {
			r := c.BankRate.String()
			fx.BankRate = &r
		}
		out.Fx = &fx
	}
	return out
}

func hintToAPI(h Hint, me uuid.UUID) api.Hint {
	return api.Hint{Id: h.ID, Code: api.HintCode(h.Code), AccountKey: h.AccountKey, AccountLabel: h.AccountLabel,
		Paid: h.Paid.StringFixed(2), Saving: h.Saving.StringFixed(2), Count: h.Count, AltKey: h.AltKey, AltLabel: h.AltLabel,
		Dismissed: h.Dismissed, Mine: h.OwnerID == me, Shared: h.Visibility == scope.Household, HasTask: h.TaskKey != ""}
}

func overviewToAPI(o Overview, me uuid.UUID) api.Overview {
	p, e, cl := totalFields(o.Total)
	out := api.Overview{From: openapi_types.Date{Time: o.From}, To: openapi_types.Date{Time: o.To},
		Total:      api.Total{Paid: p, Estimated: e, Claimed: cl, Count: o.Total.Count},
		Categories: make([]api.CategoryTotal, 0, len(o.Categories)), Accounts: make([]api.AccountTotal, 0, len(o.Accounts)),
		Items: make([]api.Item, 0, len(o.Items)), Hints: make([]api.Hint, 0, len(o.Hints)), AccountFees: o.AccountFees,
		CheckedAt: o.CheckedAt}
	for _, c := range o.Categories {
		out.Categories = append(out.Categories, categoryToAPI(c))
	}
	for _, a := range o.Accounts {
		p, e, cl := totalFields(a.Total)
		at := api.AccountTotal{Key: a.Key, Label: a.Label, Shared: a.Shared, Paid: p, Estimated: e, Claimed: cl, Count: a.Count,
			Kinds: make([]api.CategoryTotal, 0, len(a.Kinds))}
		for _, k := range a.Kinds {
			at.Kinds = append(at.Kinds, categoryToAPI(k))
		}
		out.Accounts = append(out.Accounts, at)
	}
	for _, it := range o.Items {
		out.Items = append(out.Items, itemToAPI(it, me))
	}
	for _, h := range o.Hints {
		out.Hints = append(out.Hints, hintToAPI(h, me))
	}
	return out
}

// GetFees implements api.StrictServerInterface.
func (s *Server) GetFees(ctx context.Context, _ api.GetFeesRequestObject) (api.GetFeesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetFees200JSONResponse(overviewToAPI(o, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetFeesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// CheckFees implements api.StrictServerInterface.
func (s *Server) CheckFees(ctx context.Context, _ api.CheckFeesRequestObject) (api.CheckFeesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestRun(ctx, sc); err == nil {
			return api.CheckFees202Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.CheckFeesdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetFeeItemDismissed implements api.StrictServerInterface.
func (s *Server) SetFeeItemDismissed(ctx context.Context, req api.SetFeeItemDismissedRequestObject) (api.SetFeeItemDismissedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		if err = s.uc.SetItemDismissed(ctx, sc, req.Id, req.Body.Dismissed); err == nil {
			return api.SetFeeItemDismissed204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetFeeItemDismisseddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetFeeHintDismissed implements api.StrictServerInterface.
func (s *Server) SetFeeHintDismissed(ctx context.Context, req api.SetFeeHintDismissedRequestObject) (api.SetFeeHintDismissedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		if err = s.uc.SetHintDismissed(ctx, sc, req.Id, req.Body.Dismissed); err == nil {
			return api.SetFeeHintDismissed204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetFeeHintDismisseddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
