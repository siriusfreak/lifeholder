package syshealth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/syshealth/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Overview(ctx context.Context, sc scope.Scope) (Overview, error)
	Freshness(ctx context.Context, sc scope.Scope) ([]Freshness, error)
	RequestScan(ctx context.Context, sc scope.Scope) error
	Retry(ctx context.Context, sc scope.Scope, id int64) error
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

func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func overviewToAPI(o Overview) api.Overview {
	out := api.Overview{CheckedAt: o.CheckedAt.UTC(), Sources: make([]api.Source, 0, len(o.Sources)),
		FailedJobs: make([]api.FailedJob, 0, len(o.FailedJobs))}
	for _, s := range o.Sources {
		src := api.Source{Key: api.SourceKey(s.Key), Status: api.Status(s.Status), Integration: s.Integration,
			LastSuccessAt: utc(s.LastSuccessAt), LastFailureAt: utc(s.LastFailureAt), Failures: s.Failures, LastError: s.LastError,
			Kinds: make([]api.KindHealth, 0, len(s.Kinds)), Accounts: s.Accounts, StaleAccounts: s.StaleAccounts, Alerted: s.Alerted}
		for _, k := range s.Kinds {
			src.Kinds = append(src.Kinds, api.KindHealth{Kind: k.Kind, System: k.System, LastSuccessAt: utc(k.LastSuccessAt),
				LastFailureAt: utc(k.LastFailureAt), Failures: k.Failures, LastError: k.LastError})
		}
		out.Sources = append(out.Sources, src)
	}
	for _, j := range o.FailedJobs {
		out.FailedJobs = append(out.FailedJobs, api.FailedJob{Id: j.ID, Kind: j.Kind, Source: api.SourceKey(j.Source),
			State: api.FailedJobState(j.State), Attempt: j.Attempt, MaxAttempts: j.MaxAttempts, Error: j.Error, At: j.At.UTC(),
			System: j.System})
	}
	out.Llm = api.LLM{Configured: o.LLM.Configured, SpentTodayUsd: o.LLM.SpentToday, LimitUsd: o.LLM.LimitUSD,
		Days: make([]api.DaySpend, 0, len(o.LLM.Days)), Calls24h: o.LLM.Calls, Errors24h: o.LLM.Errors}
	for _, d := range o.LLM.Days {
		t, err := time.Parse(time.DateOnly, d.Day)
		if err != nil {
			continue
		}
		out.Llm.Days = append(out.Llm.Days, api.DaySpend{Day: openapi_types.Date{Time: t}, Usd: d.USD})
	}
	return out
}

// GetSourceHealth implements api.StrictServerInterface.
func (s *Server) GetSourceHealth(ctx context.Context, _ api.GetSourceHealthRequestObject) (api.GetSourceHealthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var o Overview
		if o, err = s.uc.Overview(ctx, sc); err == nil {
			return api.GetSourceHealth200JSONResponse(overviewToAPI(o)), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.GetSourceHealthdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// GetSourceFreshness implements api.StrictServerInterface.
func (s *Server) GetSourceFreshness(ctx context.Context, _ api.GetSourceFreshnessRequestObject) (api.GetSourceFreshnessResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var fs []Freshness
		if fs, err = s.uc.Freshness(ctx, sc); err == nil {
			out := make([]api.Freshness, 0, len(fs))
			for _, f := range fs {
				out = append(out, api.Freshness{Source: api.SourceKey(f.Source), Status: api.Status(f.Status),
					LastSuccessAt: utc(f.LastSuccessAt)})
			}
			return api.GetSourceFreshness200JSONResponse(out), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.GetSourceFreshnessdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// CheckSourceHealth implements api.StrictServerInterface.
func (s *Server) CheckSourceHealth(ctx context.Context, _ api.CheckSourceHealthRequestObject) (api.CheckSourceHealthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.RequestScan(ctx, sc); err == nil {
			return api.CheckSourceHealth202Response{}, nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.CheckSourceHealthdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// RetrySourceJob implements api.StrictServerInterface.
func (s *Server) RetrySourceJob(ctx context.Context, req api.RetrySourceJobRequestObject) (api.RetrySourceJobResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Retry(ctx, sc, req.Id); err == nil {
			return api.RetrySourceJob202Response{}, nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.RetrySourceJobdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}
