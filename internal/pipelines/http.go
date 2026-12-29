package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/pipelines/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	List(ctx context.Context, s scope.Scope, ls ListScope) ([]Rule, error)
	Get(ctx context.Context, s scope.Scope, id uuid.UUID) (Rule, error)
	Create(ctx context.Context, s scope.Scope, d Draft, enabled bool) (Rule, error)
	Update(ctx context.Context, s scope.Scope, id uuid.UUID, p Patch) (Rule, error)
	Delete(ctx context.Context, s scope.Scope, id uuid.UUID) error
	DryRun(ctx context.Context, s scope.Scope, id uuid.UUID, n int) (DryRunResult, error)
	DryRunDraft(ctx context.Context, s scope.Scope, d Draft, n int) (DryRunResult, error)
	Runs(ctx context.Context, s scope.Scope, rule *uuid.UUID, limit int) ([]Run, error)
	Catalog() (Catalog, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// maxBody bounds JSON request bodies: five steps with params and a 4000-character condition.
const maxBody = 64 << 10

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(maxBody)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// problem maps domain errors to problems with stable codes; ok is false for unexpected errors.
// Validation errors carry one field error per problem so the editor marks the input.
func problem(err error) (int, apicommon.Problem, bool) {
	p := func(status int, code, detail string) (int, apicommon.Problem, bool) {
		return status, apicommon.NewProblem(status, code, detail), true
	}
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		fes := make([]apicommon.FieldError, len(ve.Problems))
		for i, pr := range ve.Problems {
			fes[i] = apicommon.FieldError{Field: pr.Field, Message: pr.Message, Code: apicommon.Ptr("invalid_rule")}
		}
		st := http.StatusUnprocessableEntity
		return st, apicommon.NewProblem(st, "invalid_rule", "the rule does not type-check").WithErrors(fes...), true
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrForbidden):
		return p(http.StatusForbidden, "not_owner", "only the owner may change this rule")
	case errors.Is(err, ErrSystem):
		return p(http.StatusConflict, "system_rule", "built-in rules can only be switched on or off")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return 0, apicommon.Problem{}, false
}

// ListRules implements api.StrictServerInterface.
func (s *Server) ListRules(ctx context.Context, req api.ListRulesRequestObject) (api.ListRulesResponseObject, error) {
	fail := func(err error) (api.ListRulesResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListRulesdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var ls ListScope
	if req.Params.Scope != nil {
		ls = ListScope(*req.Params.Scope)
	}
	rules, err := s.uc.List(ctx, sc, ls)
	if err != nil {
		return fail(err)
	}
	out := api.ListRules200JSONResponse{Items: make([]api.Rule, len(rules))}
	for i, r := range rules {
		out.Items[i] = ruleToAPI(r, sc)
	}
	return out, nil
}

// CreateRule implements api.StrictServerInterface.
func (s *Server) CreateRule(ctx context.Context, req api.CreateRuleRequestObject) (api.CreateRuleResponseObject, error) {
	fail := func(err error) (api.CreateRuleResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.CreateRuledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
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
	r, err := s.uc.Create(ctx, sc, draftFromAPI(*req.Body), req.Body.Enabled != nil && *req.Body.Enabled)
	if err != nil {
		return fail(err)
	}
	return api.CreateRule201JSONResponse(ruleToAPI(r, sc)), nil
}

// GetRule implements api.StrictServerInterface.
func (s *Server) GetRule(ctx context.Context, req api.GetRuleRequestObject) (api.GetRuleResponseObject, error) {
	fail := func(err error) (api.GetRuleResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.GetRuledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	r, err := s.uc.Get(ctx, sc, req.Id)
	if err != nil {
		return fail(err)
	}
	return api.GetRule200JSONResponse(ruleToAPI(r, sc)), nil
}

// UpdateRule implements api.StrictServerInterface.
func (s *Server) UpdateRule(ctx context.Context, req api.UpdateRuleRequestObject) (api.UpdateRuleResponseObject, error) {
	fail := func(err error) (api.UpdateRuleResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.UpdateRuledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	var p Patch
	if b := req.Body; b != nil {
		p.Name, p.TriggerKind, p.Condition, p.Enabled = b.Name, b.TriggerKind, b.Condition, b.Enabled
		if b.Steps != nil {
			steps := stepsFromAPI(*b.Steps)
			p.Steps = &steps
		}
		if b.Visibility != nil {
			v := scope.Visibility(*b.Visibility)
			p.Visibility = &v
		}
	}
	r, err := s.uc.Update(ctx, sc, req.Id, p)
	if err != nil {
		return fail(err)
	}
	return api.UpdateRule200JSONResponse(ruleToAPI(r, sc)), nil
}

// DeleteRule implements api.StrictServerInterface.
func (s *Server) DeleteRule(ctx context.Context, req api.DeleteRuleRequestObject) (api.DeleteRuleResponseObject, error) {
	fail := func(err error) (api.DeleteRuleResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.DeleteRuledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	if err := s.uc.Delete(ctx, sc, req.Id); err != nil {
		return fail(err)
	}
	return api.DeleteRule204Response{}, nil
}

// DryRunRule implements api.StrictServerInterface.
func (s *Server) DryRunRule(ctx context.Context, req api.DryRunRuleRequestObject) (api.DryRunRuleResponseObject, error) {
	fail := func(err error) (api.DryRunRuleResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.DryRunRuledefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	n := 0
	if req.Body != nil && req.Body.Limit != nil {
		n = int(*req.Body.Limit)
	}
	res, err := s.uc.DryRun(ctx, sc, req.Id, n)
	if err != nil {
		return fail(err)
	}
	return api.DryRunRule200JSONResponse(dryRunToAPI(res)), nil
}

// DryRunDraft implements api.StrictServerInterface.
func (s *Server) DryRunDraft(ctx context.Context, req api.DryRunDraftRequestObject) (api.DryRunDraftResponseObject, error) {
	fail := func(err error) (api.DryRunDraftResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.DryRunDraftdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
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
	n := 0
	if req.Body.Limit != nil {
		n = int(*req.Body.Limit)
	}
	res, err := s.uc.DryRunDraft(ctx, sc, draftFromAPI(req.Body.Rule), n)
	if err != nil {
		return fail(err)
	}
	return api.DryRunDraft200JSONResponse(dryRunToAPI(res)), nil
}

// ListRuns implements api.StrictServerInterface.
func (s *Server) ListRuns(ctx context.Context, req api.ListRunsRequestObject) (api.ListRunsResponseObject, error) {
	fail := func(err error) (api.ListRunsResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.ListRunsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	limit := 0
	if req.Params.Limit != nil {
		if *req.Params.Limit < 1 {
			return fail(fmt.Errorf("%w: limit", ErrInvalid))
		}
		limit = int(*req.Params.Limit)
	}
	runs, err := s.uc.Runs(ctx, sc, req.Params.RuleId, limit)
	if err != nil {
		return fail(err)
	}
	out := api.ListRuns200JSONResponse{Items: make([]api.Run, len(runs))}
	for i, r := range runs {
		out.Items[i] = runToAPI(r, sc)
	}
	return out, nil
}

// GetCatalog implements api.StrictServerInterface.
func (s *Server) GetCatalog(ctx context.Context, _ api.GetCatalogRequestObject) (api.GetCatalogResponseObject, error) {
	fail := func(err error) (api.GetCatalogResponseObject, error) {
		if st, p, ok := problem(err); ok {
			return api.GetCatalogdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: p}, nil
		}
		return nil, err
	}
	if _, err := scope.Require(ctx); err != nil {
		return fail(err)
	}
	c, err := s.uc.Catalog()
	if err != nil {
		return fail(err)
	}
	out := api.GetCatalog200JSONResponse{Triggers: make([]api.Trigger, len(c.Triggers)),
		Actions: make([]api.ActionInfo, len(c.Actions)), Functions: c.Functions}
	for i, t := range c.Triggers {
		fs := make([]api.Field, len(t.Fields))
		for j, f := range t.Fields {
			fs[j] = api.Field{Name: f.Name, Type: api.FieldType(f.Type)}
		}
		out.Triggers[i] = api.Trigger{Kind: t.Kind, SubjectKind: t.SubjectKind, Description: t.Description, Fields: fs}
	}
	for i, a := range c.Actions {
		var schema map[string]any
		if err := json.Unmarshal(a.ParamsSchema, &schema); err != nil {
			return nil, err
		}
		out.Actions[i] = api.ActionInfo{Kind: a.Kind, ParamsSchema: schema, AutoApprove: a.AutoApprove, External: a.External}
	}
	return out, nil
}

func draftFromAPI(in api.RuleInput) Draft {
	d := Draft{Name: in.Name, TriggerKind: in.TriggerKind, Steps: stepsFromAPI(in.Steps)}
	if in.Condition != nil {
		d.Condition = *in.Condition
	}
	if in.Visibility != nil {
		d.Visibility = scope.Visibility(*in.Visibility)
	}
	return d
}

func stepsFromAPI(in []api.Step) []Step {
	out := make([]Step, len(in))
	for i, st := range in {
		out[i] = Step{Action: st.Action, Params: st.Params, Auto: st.Auto != nil && *st.Auto}
	}
	return out
}

func ruleToAPI(r Rule, sc scope.Scope) api.Rule {
	steps := make([]api.Step, len(r.Steps))
	for i, st := range r.Steps {
		steps[i] = api.Step{Action: st.Action, Params: nonNilParams(st.Params), Auto: apicommon.Ptr(st.Auto)}
	}
	return api.Rule{Id: r.ID, OwnerId: r.OwnerID, IsMine: r.OwnerID == sc.UserID, Visibility: apicommon.Visibility(r.Visibility),
		Name: r.Name, TriggerKind: r.TriggerKind, Condition: r.Condition, Steps: steps, Enabled: r.Enabled, Trial: r.Trial,
		Origin: api.Origin(r.Origin), RunCount: int32(r.RunCount), LastRunAt: r.LastRunAt, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

func dryRunToAPI(res DryRunResult) api.DryRunResult {
	out := api.DryRunResult{Evaluated: int32(res.Evaluated), Matched: int32(res.Matched), Failed: int32(res.Failed),
		Samples: make([]api.DryRunSample, len(res.Samples))}
	if res.FirstError != "" {
		out.FirstError = &res.FirstError
	}
	for i, sm := range res.Samples {
		steps := make([]api.RenderedStep, len(sm.Steps))
		for j, st := range sm.Steps {
			var params map[string]any
			_ = json.Unmarshal(st.Params, &params) // rendered from a validated JSON object
			steps[j] = api.RenderedStep{Action: st.Action, Params: params, Auto: st.Auto}
		}
		out.Samples[i] = api.DryRunSample{EventId: sm.EventID, EventKind: sm.EventKind, CreatedAt: sm.CreatedAt, Steps: steps,
			Subject: apicommon.EvidenceRef{SubjectKind: sm.SubjectKind, SubjectId: sm.SubjectID}}
	}
	return out
}

func runToAPI(r Run, sc scope.Scope) api.Run {
	steps := make([]api.RunStep, len(r.Steps))
	for i, st := range r.Steps {
		steps[i] = api.RunStep{Action: st.Action, ProposalId: st.ProposalID, Auto: st.Auto, Status: st.Status}
	}
	out := api.Run{Id: r.ID, RuleId: r.RuleID, RuleName: r.RuleName, IsMine: r.OwnerID == sc.UserID,
		Visibility: apicommon.Visibility(r.Visibility), EventId: r.EventID, EventKind: r.EventKind,
		Subject: apicommon.EvidenceRef{SubjectKind: r.SubjectKind, SubjectId: r.SubjectID}, Status: api.RunStatus(r.Status),
		Steps: steps, CreatedAt: r.CreatedAt}
	if r.Error != "" {
		out.Error = &r.Error
	}
	return out
}

// Catalog is what the rule editor offers.
type Catalog struct {
	Triggers  []TriggerInfo
	Actions   []ActionInfo
	Functions []string
}

// ActionInfo describes one registered action.
type ActionInfo struct {
	Kind         string
	ParamsSchema json.RawMessage
	AutoApprove  bool
	External     bool
}

// Catalog lists triggers, actions and helper functions.
func (svc *Service) Catalog() (Catalog, error) {
	if err := svc.en.ready(); err != nil {
		return Catalog{}, err
	}
	c := Catalog{Triggers: svc.en.compiler.Triggers(), Functions: []string{"day(time) string", "addDays(time, int) time"}}
	for _, k := range svc.en.actions.Kinds() {
		a, _ := svc.en.actions.Get(k)
		c.Actions = append(c.Actions, ActionInfo{Kind: k, ParamsSchema: a.ParamsSchema(), AutoApprove: autoApprovable(a), External: external(a)})
	}
	return c, nil
}
