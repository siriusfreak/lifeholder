package llmlog

import (
	"context"

	"connectrpc.com/connect/v2"

	llmlogv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/llmlog/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/llmlog/v1/llmlogv1connect"
	"github.com/siriusfreak/lifeholder/internal/llmlog/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.llmlog.v1.LlmLogService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/llmlog.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ llmlogv1connect.LlmLogServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds LlmLogService to server.
func (s *RPCServer) Register(server *connect.Server) {
	llmlogv1connect.RegisterLlmLogServiceHandler(server, s)
}

// ListLlmCalls implements llmlogv1connect.LlmLogServiceHandler.
func (s *RPCServer) ListLlmCalls(ctx context.Context, req *llmlogv1.ListLlmCallsRequest) (*llmlogv1.ListLlmCallsResponse, error) {
	in := api.ListLLMCallsRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ListLLMCalls(ctx, in)
	return restbridge.Answer(out, err, "", &llmlogv1.ListLlmCallsResponse{})
}

// ClearLlmCalls implements llmlogv1connect.LlmLogServiceHandler.
func (s *RPCServer) ClearLlmCalls(ctx context.Context, req *llmlogv1.ClearLlmCallsRequest) (*llmlogv1.ClearLlmCallsResponse, error) {
	out, err := s.rest.ClearLLMCalls(ctx, api.ClearLLMCallsRequestObject{})
	return restbridge.Answer(out, err, "", &llmlogv1.ClearLlmCallsResponse{})
}

// GetRedactionSettings implements llmlogv1connect.LlmLogServiceHandler.
func (s *RPCServer) GetRedactionSettings(ctx context.Context, req *llmlogv1.GetRedactionSettingsRequest) (*llmlogv1.GetRedactionSettingsResponse, error) {
	out, err := s.rest.GetRedactionSettings(ctx, api.GetRedactionSettingsRequestObject{})
	return restbridge.Answer(out, err, "settings", &llmlogv1.GetRedactionSettingsResponse{})
}

// PutRedactionSettings implements llmlogv1connect.LlmLogServiceHandler.
func (s *RPCServer) PutRedactionSettings(ctx context.Context, req *llmlogv1.PutRedactionSettingsRequest) (*llmlogv1.PutRedactionSettingsResponse, error) {
	in := api.PutRedactionSettingsRequestObject{Body: new(api.PutRedactionSettingsJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.PutRedactionSettings(ctx, in)
	return restbridge.Answer(out, err, "settings", &llmlogv1.PutRedactionSettingsResponse{})
}
