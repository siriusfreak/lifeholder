package fx

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"

	fxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/fx/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/fx/v1/fxv1connect"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.fx.v1.FxService for the web app (ARCH-V2 §7.3, Этап 3): the same use
// cases as the REST Server, which stays until the web app has moved over.
type RPCServer struct{ uc UseCases }

var _ fxv1connect.FxServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds FxService to s.
func (s *RPCServer) Register(server *connect.Server) { fxv1connect.RegisterFxServiceHandler(server, s) }

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

// GetFxStatus implements fxv1connect.FxServiceHandler.
func (s *RPCServer) GetFxStatus(ctx context.Context, _ *fxv1.GetFxStatusRequest) (*fxv1.GetFxStatusResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	st, err := s.uc.Status(ctx, sc)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &fxv1.GetFxStatusResponse{Enabled: st.Enabled, Currencies: st.Currencies}
	if st.Latest != nil {
		d := clock.FormatDate(*st.Latest)
		out.LatestDay = &d
	}
	return out, nil
}

// GetFxRates implements fxv1connect.FxServiceHandler.
func (s *RPCServer) GetFxRates(ctx context.Context, req *fxv1.GetFxRatesRequest) (*fxv1.GetFxRatesResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	from, err := clock.ParseDate(req.GetFrom())
	if err != nil {
		return nil, apperr.Under("from", err)
	}
	to, err := clock.ParseDate(req.GetTo())
	if err != nil {
		return nil, apperr.Under("to", err)
	}
	qs, err := s.uc.Series(ctx, sc, req.GetCurrency(), from, to)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &fxv1.GetFxRatesResponse{Currency: fxport.Normalize(req.GetCurrency()), Quotes: make([]*fxv1.Quote, len(qs))}
	for i, q := range qs {
		out.Quotes[i] = &fxv1.Quote{Day: clock.FormatDate(q.Day), PerEur: q.PerEUR.String()}
	}
	return out, nil
}
