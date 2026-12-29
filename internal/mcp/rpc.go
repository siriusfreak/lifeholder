package mcp

import (
	"context"

	"connectrpc.com/connect/v2"

	mcpv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1/mcpv1connect"
	"github.com/siriusfreak/lifeholder/internal/mcp/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.mcp.v1.TokenService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/mcp.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ mcpv1connect.TokenServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds TokenService to server.
func (s *RPCServer) Register(server *connect.Server) {
	mcpv1connect.RegisterTokenServiceHandler(server, s)
}

// ListMcpTokens implements mcpv1connect.TokenServiceHandler.
func (s *RPCServer) ListMcpTokens(ctx context.Context, req *mcpv1.ListMcpTokensRequest) (*mcpv1.ListMcpTokensResponse, error) {
	out, err := s.rest.ListMcpTokens(ctx, api.ListMcpTokensRequestObject{})
	return restbridge.Answer(out, err, "", &mcpv1.ListMcpTokensResponse{})
}

// CreateMcpToken implements mcpv1connect.TokenServiceHandler.
func (s *RPCServer) CreateMcpToken(ctx context.Context, req *mcpv1.CreateMcpTokenRequest) (*mcpv1.CreateMcpTokenResponse, error) {
	in := api.CreateMcpTokenRequestObject{Body: new(api.CreateMcpTokenJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateMcpToken(ctx, in)
	return restbridge.Answer(out, err, "", &mcpv1.CreateMcpTokenResponse{})
}

// UpdateMcpToken implements mcpv1connect.TokenServiceHandler.
func (s *RPCServer) UpdateMcpToken(ctx context.Context, req *mcpv1.UpdateMcpTokenRequest) (*mcpv1.UpdateMcpTokenResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UpdateMcpTokenRequestObject{Id: id, Body: new(api.UpdateMcpTokenJSONRequestBody)}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UpdateMcpToken(ctx, in)
	return restbridge.Answer(out, err, "mcp_token", &mcpv1.UpdateMcpTokenResponse{})
}

// RevokeMcpToken implements mcpv1connect.TokenServiceHandler.
func (s *RPCServer) RevokeMcpToken(ctx context.Context, req *mcpv1.RevokeMcpTokenRequest) (*mcpv1.RevokeMcpTokenResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.RevokeMcpTokenRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.RevokeMcpToken(ctx, in)
	return restbridge.Answer(out, err, "", &mcpv1.RevokeMcpTokenResponse{})
}
