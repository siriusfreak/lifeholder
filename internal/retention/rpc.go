package retention

import (
	"context"

	"connectrpc.com/connect/v2"

	retentionv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/retention/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/retention/v1/retentionv1connect"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/internal/retention/api"
)

// RPCServer is lifeholder.retention.v1.RetentionService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/retention.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ retentionv1connect.RetentionServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds RetentionService to server.
func (s *RPCServer) Register(server *connect.Server) {
	retentionv1connect.RegisterRetentionServiceHandler(server, s)
}

// GetRetention implements retentionv1connect.RetentionServiceHandler.
func (s *RPCServer) GetRetention(ctx context.Context, req *retentionv1.GetRetentionRequest) (*retentionv1.GetRetentionResponse, error) {
	out, err := s.rest.GetRetention(ctx, api.GetRetentionRequestObject{})
	return restbridge.Answer(out, err, "", &retentionv1.GetRetentionResponse{})
}

// MarkShredded implements retentionv1connect.RetentionServiceHandler.
func (s *RPCServer) MarkShredded(ctx context.Context, req *retentionv1.MarkShreddedRequest) (*retentionv1.MarkShreddedResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.MarkShreddedRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.MarkShredded(ctx, in)
	return restbridge.Answer(out, err, "", &retentionv1.MarkShreddedResponse{})
}

// UndoShredded implements retentionv1connect.RetentionServiceHandler.
func (s *RPCServer) UndoShredded(ctx context.Context, req *retentionv1.UndoShreddedRequest) (*retentionv1.UndoShreddedResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.UndoShreddedRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.UndoShredded(ctx, in)
	return restbridge.Answer(out, err, "", &retentionv1.UndoShreddedResponse{})
}
