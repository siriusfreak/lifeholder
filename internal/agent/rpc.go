package agent

import (
	"context"

	"connectrpc.com/connect/v2"

	"github.com/siriusfreak/lifeholder/internal/agent/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
)

// RPCServer is lifeholder.agent.v1.ChatService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/agent.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ agentv1connect.ChatServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds ChatService to server.
func (s *RPCServer) Register(server *connect.Server) {
	agentv1connect.RegisterChatServiceHandler(server, s)
}

// GetAgentInfo implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) GetAgentInfo(ctx context.Context, req *agentv1.GetAgentInfoRequest) (*agentv1.GetAgentInfoResponse, error) {
	out, err := s.rest.GetAgentInfo(ctx, api.GetAgentInfoRequestObject{})
	return restbridge.Answer(out, err, "", &agentv1.GetAgentInfoResponse{})
}

// ListSessions implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) ListSessions(ctx context.Context, req *agentv1.ListSessionsRequest) (*agentv1.ListSessionsResponse, error) {
	out, err := s.rest.ListSessions(ctx, api.ListSessionsRequestObject{})
	return restbridge.Answer(out, err, "", &agentv1.ListSessionsResponse{})
}

// CreateSession implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) CreateSession(ctx context.Context, req *agentv1.CreateSessionRequest) (*agentv1.CreateSessionResponse, error) {
	in := api.CreateSessionRequestObject{Body: new(api.CreateSessionJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateSession(ctx, in)
	return restbridge.Answer(out, err, "session", &agentv1.CreateSessionResponse{})
}

// RenameSession implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) RenameSession(ctx context.Context, req *agentv1.RenameSessionRequest) (*agentv1.RenameSessionResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.RenameSessionRequestObject{Id: id, Body: new(api.RenameSessionJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.RenameSession(ctx, in)
	return restbridge.Answer(out, err, "session", &agentv1.RenameSessionResponse{})
}

// DeleteSession implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) DeleteSession(ctx context.Context, req *agentv1.DeleteSessionRequest) (*agentv1.DeleteSessionResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DeleteSessionRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DeleteSession(ctx, in)
	return restbridge.Answer(out, err, "", &agentv1.DeleteSessionResponse{})
}

// ListMessages implements agentv1connect.ChatServiceHandler.
func (s *RPCServer) ListMessages(ctx context.Context, req *agentv1.ListMessagesRequest) (*agentv1.ListMessagesResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.ListMessagesRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ListMessages(ctx, in)
	return restbridge.Answer(out, err, "", &agentv1.ListMessagesResponse{})
}
