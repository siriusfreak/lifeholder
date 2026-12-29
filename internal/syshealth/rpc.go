package syshealth

import (
	"context"

	"connectrpc.com/connect/v2"

	syshealthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/syshealth/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/syshealth/v1/syshealthv1connect"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/internal/syshealth/api"
)

// RPCServer is lifeholder.syshealth.v1.SourceHealthService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/syshealth.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ syshealthv1connect.SourceHealthServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds SourceHealthService to server.
func (s *RPCServer) Register(server *connect.Server) {
	syshealthv1connect.RegisterSourceHealthServiceHandler(server, s)
}

// GetSourceHealth implements syshealthv1connect.SourceHealthServiceHandler.
func (s *RPCServer) GetSourceHealth(ctx context.Context, req *syshealthv1.GetSourceHealthRequest) (*syshealthv1.GetSourceHealthResponse, error) {
	out, err := s.rest.GetSourceHealth(ctx, api.GetSourceHealthRequestObject{})
	return restbridge.Answer(out, err, "", &syshealthv1.GetSourceHealthResponse{})
}

// GetSourceFreshness implements syshealthv1connect.SourceHealthServiceHandler.
func (s *RPCServer) GetSourceFreshness(ctx context.Context, req *syshealthv1.GetSourceFreshnessRequest) (*syshealthv1.GetSourceFreshnessResponse, error) {
	out, err := s.rest.GetSourceFreshness(ctx, api.GetSourceFreshnessRequestObject{})
	return restbridge.Answer(out, err, "items", &syshealthv1.GetSourceFreshnessResponse{})
}

// CheckSourceHealth implements syshealthv1connect.SourceHealthServiceHandler.
func (s *RPCServer) CheckSourceHealth(ctx context.Context, req *syshealthv1.CheckSourceHealthRequest) (*syshealthv1.CheckSourceHealthResponse, error) {
	out, err := s.rest.CheckSourceHealth(ctx, api.CheckSourceHealthRequestObject{})
	return restbridge.Answer(out, err, "", &syshealthv1.CheckSourceHealthResponse{})
}

// RetrySourceJob implements syshealthv1connect.SourceHealthServiceHandler.
func (s *RPCServer) RetrySourceJob(ctx context.Context, req *syshealthv1.RetrySourceJobRequest) (*syshealthv1.RetrySourceJobResponse, error) {
	in := api.RetrySourceJobRequestObject{Id: req.GetId()}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.RetrySourceJob(ctx, in)
	return restbridge.Answer(out, err, "", &syshealthv1.RetrySourceJobResponse{})
}
