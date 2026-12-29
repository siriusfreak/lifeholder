package history

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/history/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	RecordHistory(ctx context.Context, sc scope.Scope, table string, id uuid.UUID, limit int) ([]Change, error)
	Runs(ctx context.Context, sc scope.Scope, f RunFilter) ([]Run, error)
	Run(ctx context.Context, sc scope.Scope, run uuid.UUID) (RunDetail, error)
	Revert(ctx context.Context, sc scope.Scope, run uuid.UUID) (RevertResult, error)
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
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrTooLarge):
		return p(http.StatusConflict, "run_too_large", "")
	}
	return problemResponse{}, false
}

func changeToAPI(c Change) api.Change {
	out := api.Change{Id: c.ID, Table: api.Table(c.Table), RowId: c.RowID, Op: api.Op(c.Op),
		Fields: make([]api.FieldChange, 0, len(c.Fields)), ActorKind: api.ActorKind(c.ActorKind), ActorId: c.ActorID,
		RunId: c.RunID, At: c.At}
	if c.RunLabel != "" {
		l := c.RunLabel
		out.RunLabel = &l
	}
	for _, f := range c.Fields {
		out.Fields = append(out.Fields, api.FieldChange{Column: f.Column, Old: jsonValue(f.Old), New: jsonValue(f.New)})
	}
	return out
}

// jsonValue passes a stored JSON value through unchanged (a nil one is JSON null).
func jsonValue(v []byte) any {
	if len(v) == 0 {
		return nil
	}
	return rawJSON(v)
}

// rawJSON marshals as itself: amounts keep the digits Postgres printed.
type rawJSON []byte

func (r rawJSON) MarshalJSON() ([]byte, error) { return r, nil }

func changesToAPI(cs []Change) []api.Change {
	out := make([]api.Change, 0, len(cs))
	for _, c := range cs {
		out = append(out, changeToAPI(c))
	}
	return out
}

func runToAPI(r Run) api.RunSummary {
	out := api.RunSummary{RunId: r.RunID, ActorKind: api.ActorKind(r.ActorKind), ActorId: r.ActorID, Label: r.Label,
		StartedAt: r.StartedAt, EndedAt: r.EndedAt, Rows: r.Rows, Updates: r.Updates, Inserts: r.Inserts,
		Deletes: r.Deletes, Tables: make([]api.Table, 0, len(r.Tables))}
	for _, t := range r.Tables {
		out.Tables = append(out.Tables, api.Table(t))
	}
	return out
}

func revertToAPI(r RevertResult) api.RevertResult {
	out := api.RevertResult{Reverted: r.Reverted, Skipped: r.Skipped, Conflicts: make([]api.Conflict, 0, len(r.Conflicts))}
	for _, c := range r.Conflicts {
		cols := c.Columns
		if cols == nil {
			cols = []string{}
		}
		out.Conflicts = append(out.Conflicts, api.Conflict{Table: api.Table(c.Table), RowId: c.RowID,
			Reason: api.ConflictReason(c.Reason), Columns: cols})
	}
	return out
}

func intOr(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// ListHistoryRuns implements api.StrictServerInterface.
func (s *Server) ListHistoryRuns(ctx context.Context, req api.ListHistoryRunsRequestObject) (api.ListHistoryRunsResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		f := RunFilter{Days: intOr(req.Params.Days), Limit: intOr(req.Params.Limit)}
		if req.Params.Actor != nil {
			f.Actor = string(*req.Params.Actor)
		}
		var runs []Run
		if runs, err = s.uc.Runs(ctx, sc, f); err == nil {
			out := api.RunList{Items: make([]api.RunSummary, 0, len(runs))}
			for _, r := range runs {
				out.Items = append(out.Items, runToAPI(r))
			}
			return api.ListHistoryRuns200JSONResponse(out), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.ListHistoryRunsdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetHistoryRun implements api.StrictServerInterface.
func (s *Server) GetHistoryRun(ctx context.Context, req api.GetHistoryRunRequestObject) (api.GetHistoryRunResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var d RunDetail
		if d, err = s.uc.Run(ctx, sc, req.RunId); err == nil {
			return api.GetHistoryRun200JSONResponse(api.RunDetail{Run: runToAPI(d.Run), Items: changesToAPI(d.Items),
				Truncated: d.Truncated, Preview: revertToAPI(d.Preview), TooLarge: d.TooLarge}), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetHistoryRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// RevertHistoryRun implements api.StrictServerInterface.
func (s *Server) RevertHistoryRun(ctx context.Context, req api.RevertHistoryRunRequestObject) (api.RevertHistoryRunResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r RevertResult
		if r, err = s.uc.Revert(ctx, sc, req.RunId); err == nil {
			return api.RevertHistoryRun200JSONResponse(revertToAPI(r)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.RevertHistoryRundefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// GetRecordHistory implements api.StrictServerInterface.
func (s *Server) GetRecordHistory(ctx context.Context, req api.GetRecordHistoryRequestObject) (api.GetRecordHistoryResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var cs []Change
		if cs, err = s.uc.RecordHistory(ctx, sc, string(req.Table), req.Id, intOr(req.Params.Limit)); err == nil {
			return api.GetRecordHistory200JSONResponse(api.ChangeList{Items: changesToAPI(cs)}), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetRecordHistorydefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
