package search

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/siriusfreak/lifeholder/internal/search/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// HTTPService is what the HTTP adapter needs: queries and the index coverage.
type HTTPService interface {
	Searcher
	Coverage(ctx context.Context, sc scope.Scope, ls ListScope) (Coverage, error)
}

// Server implements the generated strict server.
type Server struct{ s HTTPService }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(s HTTPService) *Server { return &Server{s: s} }

// Mount registers GET /api/search on mux behind mw.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv api.StrictServerInterface, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// Search implements api.StrictServerInterface.
func (s *Server) Search(ctx context.Context, req api.SearchRequestObject) (api.SearchResponseObject, error) {
	fail := func(status int, code, detail string) (api.SearchResponseObject, error) {
		return api.SearchdefaultApplicationProblemPlusJSONResponse{StatusCode: status, Body: apicommon.NewProblem(status, code, detail)}, nil
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(http.StatusUnauthorized, "unauthenticated", "")
	}
	p := req.Params
	q := Query{Text: p.Q, Expand: p.Expand == nil || *p.Expand}
	if p.Scope != nil {
		q.Scope = ListScope(*p.Scope)
	}
	if p.Kind != nil {
		q.Kinds = *p.Kind
	}
	if p.Limit != nil {
		if *p.Limit < 1 || *p.Limit > MaxLimit {
			return fail(http.StatusBadRequest, "bad_request", "limit must be 1..50")
		}
		q.Limit = *p.Limit
	}
	res, err := s.s.Search(ctx, sc, q)
	switch {
	case errors.Is(err, ErrInvalid):
		return fail(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, scope.ErrMissing):
		return fail(http.StatusUnauthorized, "unauthenticated", "")
	case err != nil:
		return nil, err
	}
	out := api.Search200JSONResponse{Items: make([]api.SearchHit, len(res.Hits)), Mode: api.SearchResultMode(res.Mode),
		Degraded: len(res.Degraded) > 0, DegradedReasons: make([]api.SearchResultDegradedReasons, len(res.Degraded)),
		Expanded: res.Expansion != nil}
	for i, d := range res.Degraded {
		out.DegradedReasons[i] = api.SearchResultDegradedReasons(d)
	}
	// The API names German, English and Russian; keywords of other content languages are searched
	// but not listed until it has a field for them.
	if x := res.Expansion; x != nil {
		out.Expansion = &api.Expansion{De: nonNil(x[index.LangDE]), En: nonNil(x[index.LangEN]), Ru: nonNil(x[index.LangRU])}
	}
	for i, h := range res.Hits {
		out.Items[i] = api.SearchHit{
			Ref: api.Ref{Id: h.Ref.ID, Kind: h.Ref.Kind, Title: h.Ref.Title, Url: h.Ref.URL,
				Visibility: apicommon.Visibility(h.Ref.Visibility)},
			Snippet: h.Snippet, Score: h.Score, OccurredAt: h.OccurredAt, Mine: h.Mine,
		}
		if h.Ref.Name != "" {
			out.Items[i].Ref.Name = &h.Ref.Name
		}
		if h.Ref.Amount != "" && h.Ref.Currency != "" {
			out.Items[i].Ref.Amount = &apicommon.Money{Amount: h.Ref.Amount, Currency: h.Ref.Currency}
		}
	}
	return out, nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// SearchCoverage implements api.StrictServerInterface.
func (s *Server) SearchCoverage(ctx context.Context, req api.SearchCoverageRequestObject) (api.SearchCoverageResponseObject, error) {
	fail := func(status int, code, detail string) (api.SearchCoverageResponseObject, error) {
		return api.SearchCoveragedefaultApplicationProblemPlusJSONResponse{StatusCode: status, Body: apicommon.NewProblem(status, code, detail)}, nil
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(http.StatusUnauthorized, "unauthenticated", "")
	}
	var ls ListScope
	if req.Params.Scope != nil {
		if ls = ListScope(*req.Params.Scope); !ls.Valid() {
			return fail(http.StatusBadRequest, "bad_request", "unknown scope")
		}
	}
	c, err := s.s.Coverage(ctx, sc, ls)
	switch {
	case errors.Is(err, ErrInvalid):
		return fail(http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, scope.ErrMissing):
		return fail(http.StatusUnauthorized, "unauthenticated", "")
	case err != nil:
		return nil, err
	}
	out := api.SearchCoverage200JSONResponse{Semantic: c.Semantic, Total: c.Total, Embedded: c.Embedded,
		Kinds: make([]api.KindCoverage, len(c.Kinds))}
	for i, k := range c.Kinds {
		out.Kinds[i] = api.KindCoverage{Kind: k.Kind, Total: k.Total, Embedded: k.Embedded}
	}
	return out, nil
}
