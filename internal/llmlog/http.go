package llmlog

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sort"

	"github.com/siriusfreak/lifeholder/internal/llmlog/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, sc scope.Scope, cursor string, limit int, task string) (Page, error)
	Clear(ctx context.Context, sc scope.Scope) error
	Settings(ctx context.Context, sc scope.Scope) (Settings, error)
	SetDisabled(ctx context.Context, sc scope.Scope, disabled []llm.Class) (Settings, error)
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
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(2 << 10)).Generated()},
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
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

func maskedToAPI(m map[llm.Class]int) []api.ClassCount {
	out := make([]api.ClassCount, 0, len(m))
	for _, c := range sortedClasses(m) {
		out = append(out, api.ClassCount{Class: api.RedactionClass(c), N: m[c]})
	}
	return out
}

func keptToAPI(m map[llm.Class]llm.Kept) []api.KeptCount {
	out := make([]api.KeptCount, 0, len(m))
	for _, c := range sortedClasses(m) {
		reason := api.KeptReason(m[c].Reason)
		if !reason.Valid() {
			reason = api.KeptReason(llm.KeptByTask)
		}
		out = append(out, api.KeptCount{Class: api.RedactionClass(c), N: m[c].N, Reason: reason})
	}
	return out
}

func pageToAPI(p Page) api.CallPage {
	out := api.CallPage{Items: make([]api.Call, 0, len(p.Items))}
	for _, c := range p.Items {
		out.Items = append(out.Items, api.Call{Id: c.ID, Task: c.Task, Provider: c.Provider, Model: c.Model,
			StartedAt: c.StartedAt.UTC(), DurationMs: c.DurationMS, Outcome: api.Outcome(c.Outcome),
			InputTokens: c.Usage.InputTokens, OutputTokens: c.Usage.OutputTokens, CacheReadTokens: c.Usage.CacheReadTokens,
			CacheWriteTokens: c.Usage.CacheWriteTokens, Masked: maskedToAPI(c.Masked), Kept: keptToAPI(c.Kept),
			Attachments: c.Attachments})
	}
	if p.NextCursor != "" {
		out.NextCursor = &p.NextCursor
	}
	s := p.Summary
	out.Summary = api.Summary{Days: s.Days, Calls: s.Calls, Models: make([]api.ModelUse, 0, len(s.Models)),
		Masked: maskedToAPI(s.Masked), Kept: keptToAPI(s.Kept), Attachments: s.Attachments}
	for _, m := range s.Models {
		out.Summary.Models = append(out.Summary.Models, api.ModelUse{Provider: m.Provider, Model: m.Model, Calls: m.Calls,
			InputTokens: m.Input, OutputTokens: m.Output})
	}
	return out
}

func settingsToAPI(s Settings) api.Settings {
	out := api.Settings{Classes: make([]api.ClassSetting, 0, len(llm.Classes)), TaskKeeps: []api.TaskKeep{}}
	for _, c := range llm.Classes {
		out.Classes = append(out.Classes, api.ClassSetting{Class: api.RedactionClass(c), Masked: !containsClass(s.Disabled, c)})
	}
	tasks := make([]string, 0, len(s.TaskKeeps))
	for t := range s.TaskKeeps {
		tasks = append(tasks, t)
	}
	sort.Strings(tasks)
	for _, t := range tasks {
		k := api.TaskKeep{Task: t, Classes: make([]api.RedactionClass, 0, len(s.TaskKeeps[t]))}
		for _, c := range s.TaskKeeps[t] {
			k.Classes = append(k.Classes, api.RedactionClass(c))
		}
		out.TaskKeeps = append(out.TaskKeeps, k)
	}
	return out
}

func containsClass(cs []llm.Class, c llm.Class) bool {
	for _, x := range cs {
		if x == c {
			return true
		}
	}
	return false
}

// ListLLMCalls implements api.StrictServerInterface.
func (s *Server) ListLLMCalls(ctx context.Context, req api.ListLLMCallsRequestObject) (api.ListLLMCallsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		cursor, limit, task := "", 0, ""
		if req.Params.Cursor != nil {
			cursor = *req.Params.Cursor
		}
		if req.Params.Limit != nil {
			limit = int(*req.Params.Limit)
		}
		if req.Params.Task != nil {
			task = *req.Params.Task
		}
		var p Page
		if p, err = s.uc.List(ctx, sc, cursor, limit, task); err == nil {
			return api.ListLLMCalls200JSONResponse(pageToAPI(p)), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.ListLLMCallsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// ClearLLMCalls implements api.StrictServerInterface.
func (s *Server) ClearLLMCalls(ctx context.Context, _ api.ClearLLMCallsRequestObject) (api.ClearLLMCallsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		if err = s.uc.Clear(ctx, sc); err == nil {
			return api.ClearLLMCalls204Response{}, nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.ClearLLMCallsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// GetRedactionSettings implements api.StrictServerInterface.
func (s *Server) GetRedactionSettings(ctx context.Context, _ api.GetRedactionSettingsRequestObject) (api.GetRedactionSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st Settings
		if st, err = s.uc.Settings(ctx, sc); err == nil {
			return api.GetRedactionSettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.GetRedactionSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// PutRedactionSettings implements api.StrictServerInterface.
func (s *Server) PutRedactionSettings(ctx context.Context, req api.PutRedactionSettingsRequestObject) (api.PutRedactionSettingsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil && req.Body == nil {
		err = ErrInvalid
	}
	if err == nil {
		disabled := make([]llm.Class, 0, len(req.Body.Disabled))
		for _, c := range req.Body.Disabled {
			disabled = append(disabled, llm.Class(c))
		}
		var st Settings
		if st, err = s.uc.SetDisabled(ctx, sc, disabled); err == nil {
			return api.PutRedactionSettings200JSONResponse(settingsToAPI(st)), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.PutRedactionSettingsdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}
