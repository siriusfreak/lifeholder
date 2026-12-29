package pipelines

import (
	"context"

	"connectrpc.com/connect/v2"

	pipelinesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/pipelines/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/pipelines/v1/pipelinesv1connect"
	"github.com/siriusfreak/lifeholder/internal/pipelines/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.pipelines.v1.PipelineService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/pipelines.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ pipelinesv1connect.PipelineServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds PipelineService to server.
func (s *RPCServer) Register(server *connect.Server) {
	pipelinesv1connect.RegisterPipelineServiceHandler(server, s)
}

// ListRules implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) ListRules(ctx context.Context, req *pipelinesv1.ListRulesRequest) (*pipelinesv1.ListRulesResponse, error) {
	in := api.ListRulesRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ListRules(ctx, in)
	return restbridge.Answer(out, err, "", &pipelinesv1.ListRulesResponse{})
}

// CreateRule implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) CreateRule(ctx context.Context, req *pipelinesv1.CreateRuleRequest) (*pipelinesv1.CreateRuleResponse, error) {
	in := api.CreateRuleRequestObject{Body: new(api.CreateRuleJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateRule(ctx, in)
	return restbridge.Answer(out, err, "rule", &pipelinesv1.CreateRuleResponse{})
}

// GetRule implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) GetRule(ctx context.Context, req *pipelinesv1.GetRuleRequest) (*pipelinesv1.GetRuleResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.GetRuleRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.GetRule(ctx, in)
	return restbridge.Answer(out, err, "rule", &pipelinesv1.GetRuleResponse{})
}

// UpdateRule implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) UpdateRule(ctx context.Context, req *pipelinesv1.UpdateRuleRequest) (*pipelinesv1.UpdateRuleResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateRuleRequestObject{Id: id, Body: new(api.UpdateRuleJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UpdateRule(ctx, in)
	return restbridge.Answer(out, err, "rule", &pipelinesv1.UpdateRuleResponse{})
}

// DeleteRule implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) DeleteRule(ctx context.Context, req *pipelinesv1.DeleteRuleRequest) (*pipelinesv1.DeleteRuleResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DeleteRuleRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DeleteRule(ctx, in)
	return restbridge.Answer(out, err, "", &pipelinesv1.DeleteRuleResponse{})
}

// DryRunRule implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) DryRunRule(ctx context.Context, req *pipelinesv1.DryRunRuleRequest) (*pipelinesv1.DryRunRuleResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DryRunRuleRequestObject{Id: id, Body: new(api.DryRunRuleJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DryRunRule(ctx, in)
	return restbridge.Answer(out, err, "dry_run_result", &pipelinesv1.DryRunRuleResponse{})
}

// DryRunDraft implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) DryRunDraft(ctx context.Context, req *pipelinesv1.DryRunDraftRequest) (*pipelinesv1.DryRunDraftResponse, error) {
	in := api.DryRunDraftRequestObject{Body: new(api.DryRunDraftJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DryRunDraft(ctx, in)
	return restbridge.Answer(out, err, "dry_run_result", &pipelinesv1.DryRunDraftResponse{})
}

// ListRuns implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) ListRuns(ctx context.Context, req *pipelinesv1.ListRunsRequest) (*pipelinesv1.ListRunsResponse, error) {
	in := api.ListRunsRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ListRuns(ctx, in)
	return restbridge.Answer(out, err, "", &pipelinesv1.ListRunsResponse{})
}

// GetCatalog implements pipelinesv1connect.PipelineServiceHandler.
func (s *RPCServer) GetCatalog(ctx context.Context, req *pipelinesv1.GetCatalogRequest) (*pipelinesv1.GetCatalogResponse, error) {
	out, err := s.rest.GetCatalog(ctx, api.GetCatalogRequestObject{})
	return restbridge.Answer(out, err, "", &pipelinesv1.GetCatalogResponse{})
}
