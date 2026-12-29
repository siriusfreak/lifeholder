package history

import (
	"context"

	"connectrpc.com/connect/v2"

	historyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/history/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/history/v1/historyv1connect"
	"github.com/siriusfreak/lifeholder/internal/history/api"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// RPCServer is lifeholder.history.v1.HistoryService for the web app (ARCH-V2 §7.3, Этап 8),
// generated once from api/history.yaml and kept by hand. Every RPC fills its REST operation's
// request object, runs the REST handler and answers with what it returned (restbridge), so both
// APIs answer alike, with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ historyv1connect.HistoryServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds HistoryService to server.
func (s *RPCServer) Register(server *connect.Server) {
	historyv1connect.RegisterHistoryServiceHandler(server, s)
}

// ListHistoryRuns implements historyv1connect.HistoryServiceHandler.
func (s *RPCServer) ListHistoryRuns(ctx context.Context, req *historyv1.ListHistoryRunsRequest) (*historyv1.ListHistoryRunsResponse, error) {
	in := api.ListHistoryRunsRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.ListHistoryRuns(ctx, in)
	return restbridge.Answer(out, err, "", &historyv1.ListHistoryRunsResponse{})
}

// GetHistoryRun implements historyv1connect.HistoryServiceHandler.
func (s *RPCServer) GetHistoryRun(ctx context.Context, req *historyv1.GetHistoryRunRequest) (*historyv1.GetHistoryRunResponse, error) {
	id, err := restbridge.ID("run_id", req.GetRunId())
	if err != nil {
		return nil, err
	}
	in := api.GetHistoryRunRequestObject{RunId: id}
	if err := restbridge.Request(req, []string{"run_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.GetHistoryRun(ctx, in)
	return restbridge.Answer(out, err, "", &historyv1.GetHistoryRunResponse{})
}

// RevertHistoryRun implements historyv1connect.HistoryServiceHandler.
func (s *RPCServer) RevertHistoryRun(ctx context.Context, req *historyv1.RevertHistoryRunRequest) (*historyv1.RevertHistoryRunResponse, error) {
	id, err := restbridge.ID("run_id", req.GetRunId())
	if err != nil {
		return nil, err
	}
	in := api.RevertHistoryRunRequestObject{RunId: id}
	if err := restbridge.Request(req, []string{"run_id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.RevertHistoryRun(ctx, in)
	return restbridge.Answer(out, err, "revert_result", &historyv1.RevertHistoryRunResponse{})
}

// GetRecordHistory implements historyv1connect.HistoryServiceHandler.
func (s *RPCServer) GetRecordHistory(ctx context.Context, req *historyv1.GetRecordHistoryRequest) (*historyv1.GetRecordHistoryResponse, error) {
	id, err := restbridge.ID("id", req.GetId())
	if err != nil {
		return nil, err
	}
	in := api.GetRecordHistoryRequestObject{Table: api.Table(protoconv.Short(req.GetTable())), Id: id}
	if err := restbridge.Request(req, []string{"table", "id"}, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.GetRecordHistory(ctx, in)
	return restbridge.Answer(out, err, "", &historyv1.GetRecordHistoryResponse{})
}
