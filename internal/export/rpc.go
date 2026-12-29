package export

import (
	"context"

	"connectrpc.com/connect/v2"

	exportv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1/exportv1connect"
	"github.com/siriusfreak/lifeholder/internal/export/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
)

// RPCServer is lifeholder.export.v1.ExportService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/export.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ exportv1connect.ExportServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds ExportService to server.
func (s *RPCServer) Register(server *connect.Server) {
	exportv1connect.RegisterExportServiceHandler(server, s)
}

// GetExportOverview implements exportv1connect.ExportServiceHandler.
func (s *RPCServer) GetExportOverview(ctx context.Context, req *exportv1.GetExportOverviewRequest) (*exportv1.GetExportOverviewResponse, error) {
	out, err := s.rest.GetExportOverview(ctx, api.GetExportOverviewRequestObject{})
	return restbridge.Answer(out, err, "", &exportv1.GetExportOverviewResponse{})
}

// CreateExportRun implements exportv1connect.ExportServiceHandler.
func (s *RPCServer) CreateExportRun(ctx context.Context, req *exportv1.CreateExportRunRequest) (*exportv1.CreateExportRunResponse, error) {
	in := api.CreateExportRunRequestObject{Body: new(api.CreateExportRunJSONRequestBody)}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.CreateExportRun(ctx, in)
	return restbridge.Answer(out, err, "run", &exportv1.CreateExportRunResponse{})
}

// DeleteExportRun implements exportv1connect.ExportServiceHandler.
func (s *RPCServer) DeleteExportRun(ctx context.Context, req *exportv1.DeleteExportRunRequest) (*exportv1.DeleteExportRunResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.DeleteExportRunRequestObject{Id: id}
	if err := restbridge.Request(req, []string{"id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.DeleteExportRun(ctx, in)
	return restbridge.Answer(out, err, "", &exportv1.DeleteExportRunResponse{})
}
