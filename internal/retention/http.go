package retention

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/retention/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	MarkShredded(ctx context.Context, sc scope.Scope, docID uuid.UUID) error
	UndoShredded(ctx context.Context, sc scope.Scope, docID uuid.UUID) error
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
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(1 << 10)).Generated()},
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
		return p(http.StatusConflict, "not_shreddable", err.Error())
	}
	return problemResponse{}, false
}

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

func itemToAPI(it Item, me uuid.UUID) api.Item {
	d := it.Doc
	out := api.Item{DocumentId: d.ID, Title: d.Title, Issuer: d.Issuer, DocType: d.DocType, Location: d.OriginalLocation,
		HasCopy: d.HasCopy, Mine: d.OwnerID == me, Shared: d.Visibility == scope.Household}
	if d.Date != nil {
		v := date(*d.Date)
		out.DocDate = &v
	}
	dec := it.Decision
	if dec.Rule != "" {
		r := api.RuleCode(dec.Rule)
		out.Rule = &r
	}
	if dec.KeepUntil != nil && !dec.Never() {
		v := date(*dec.KeepUntil)
		out.KeepUntil = &v
	}
	if dec.Condition != "" {
		c := api.Condition(dec.Condition)
		out.Condition = &c
	}
	if dec.Year != 0 {
		y := dec.Year
		out.Year = &y
	}
	if sh := it.Shred; sh != nil {
		out.Shredded = &api.Shred{On: date(sh.On), ByMe: sh.ByID == me, ByName: sh.ByName}
	}
	return out
}

func itemsToAPI(xs []Item, me uuid.UUID) []api.Item {
	out := make([]api.Item, 0, len(xs))
	for _, x := range xs {
		out = append(out, itemToAPI(x, me))
	}
	return out
}

func overviewToAPI(o Overview, me uuid.UUID) api.Overview {
	out := api.Overview{Today: date(o.Today), MayShred: itemsToAPI(o.MayShred, me), Never: itemsToAPI(o.Never, me),
		Keep: itemsToAPI(o.Keep, me), Shredded: itemsToAPI(o.Shredded, me), NoRule: o.NoRule, NoCopy: o.NoCopy, NoPaper: o.NoPaper,
		Rules: make([]api.Rule, 0, len(ruleTable()))}
	for _, r := range ruleTable() {
		out.Rules = append(out.Rules, api.Rule{Code: api.RuleCode(r.Code), Never: r.Never, Source: r.Source})
	}
	return out
}

// GetRetention implements api.StrictServerInterface.
func (s *Server) GetRetention(ctx context.Context, _ api.GetRetentionRequestObject) (api.GetRetentionResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetRetention200JSONResponse(overviewToAPI(o, sc.UserID)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetRetentiondefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// MarkShredded implements api.StrictServerInterface.
func (s *Server) MarkShredded(ctx context.Context, req api.MarkShreddedRequestObject) (api.MarkShreddedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.MarkShredded(ctx, sc, req.Id); err == nil {
			return api.MarkShredded204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.MarkShreddeddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// UndoShredded implements api.StrictServerInterface.
func (s *Server) UndoShredded(ctx context.Context, req api.UndoShreddedRequestObject) (api.UndoShreddedResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.UndoShredded(ctx, sc, req.Id); err == nil {
			return api.UndoShredded204Response{}, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.UndoShreddeddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
