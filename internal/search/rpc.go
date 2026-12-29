package search

import (
	"context"

	"connectrpc.com/connect/v2"

	searchv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/search/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/search/v1/searchv1connect"
	"github.com/siriusfreak/lifeholder/internal/platform/restbridge"
	"github.com/siriusfreak/lifeholder/internal/search/api"
)

// RPCServer is lifeholder.search.v1.SearchService for the web app (ARCH-V2 §7.3, Этап 8), generated
// once from api/search.yaml and kept by hand. Every RPC fills its REST operation's request object,
// runs the REST handler and answers with what it returned (restbridge), so both APIs answer alike,
// with the same scoping, while both run.
type RPCServer struct{ rest api.StrictServerInterface }

var _ searchv1connect.SearchServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter over the REST handlers.
func NewRPCServer(rest api.StrictServerInterface) *RPCServer { return &RPCServer{rest: rest} }

// Register adds SearchService to server.
func (s *RPCServer) Register(server *connect.Server) {
	searchv1connect.RegisterSearchServiceHandler(server, s)
}

// Search implements searchv1connect.SearchServiceHandler.
func (s *RPCServer) Search(ctx context.Context, req *searchv1.SearchRequest) (*searchv1.SearchResponse, error) {
	in := api.SearchRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.Search(ctx, in)
	return restbridge.Answer(out, err, "", &searchv1.SearchResponse{})
}

// SearchCoverage implements searchv1connect.SearchServiceHandler.
func (s *RPCServer) SearchCoverage(ctx context.Context, req *searchv1.SearchCoverageRequest) (*searchv1.SearchCoverageResponse, error) {
	in := api.SearchCoverageRequestObject{}
	if err := restbridge.Request(req, nil, &in); err != nil {
		return nil, err
	}
	out, err := s.rest.SearchCoverage(ctx, in)
	return restbridge.Answer(out, err, "", &searchv1.SearchCoverageResponse{})
}
