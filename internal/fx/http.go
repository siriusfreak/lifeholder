package fx

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/siriusfreak/lifeholder/internal/fx/api"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Status(ctx context.Context, sc scope.Scope) (Status, error)
	Series(ctx context.Context, sc scope.Scope, currency string, from, to time.Time) ([]fxport.Quote, error)
}

var _ UseCases = (*Service)(nil)

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the routes under /api on mux behind mw plus a body limit.
func Mount(mux *http.ServeMux, mw httpx.Chain, srv *Server, logger *slog.Logger) {
	strict := api.NewStrictHandlerWithOptions(srv, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(1 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

func problem(err error) (int, apicommon.Problem, bool) {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return http.StatusUnauthorized, apicommon.NewProblem(http.StatusUnauthorized, "unauthenticated", ""), true
	case errors.Is(err, ErrInvalid):
		return http.StatusBadRequest, apicommon.NewProblem(http.StatusBadRequest, "bad_request", err.Error()), true
	}
	return 0, apicommon.Problem{}, false
}

// GetFxStatus implements api.StrictServerInterface.
func (s *Server) GetFxStatus(ctx context.Context, _ api.GetFxStatusRequestObject) (api.GetFxStatusResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var st Status
		if st, err = s.uc.Status(ctx, sc); err == nil {
			out := api.Status{Enabled: st.Enabled, Currencies: st.Currencies}
			if out.Currencies == nil {
				out.Currencies = []string{}
			}
			if st.Latest != nil {
				out.LatestDay = &openapi_types.Date{Time: *st.Latest}
			}
			return api.GetFxStatus200JSONResponse(out), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.GetFxStatusdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}

// GetFxRates implements api.StrictServerInterface.
func (s *Server) GetFxRates(ctx context.Context, req api.GetFxRatesRequestObject) (api.GetFxRatesResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var qs []fxport.Quote
		if qs, err = s.uc.Series(ctx, sc, req.Currency, req.Params.From.Time, req.Params.To.Time); err == nil {
			out := api.Series{Currency: fxport.Normalize(req.Currency), Quotes: make([]api.Quote, 0, len(qs))}
			for _, q := range qs {
				out.Quotes = append(out.Quotes, api.Quote{Day: openapi_types.Date{Time: q.Day}, PerEur: q.PerEUR.String()})
			}
			return api.GetFxRates200JSONResponse(out), nil
		}
	}
	if code, p, ok := problem(err); ok {
		return api.GetFxRatesdefaultApplicationProblemPlusJSONResponse{StatusCode: code, Body: p}, nil
	}
	return nil, err
}
