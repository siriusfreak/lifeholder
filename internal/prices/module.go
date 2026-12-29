package prices

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/prices/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the read ports; any may be nil (without Payments the chain alone sorts the baskets).
type Deps struct {
	Mail      mailport.Payables
	Documents Documents
	Payments  finport.PaymentCategories
	Clock     clock.Clock
	Logger    *slog.Logger
}

// Module is the price history bounded context (no tables of its own).
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_prices.go).
func New(d Deps) (*Module, error) {
	if d.Logger == nil {
		return nil, errors.New("prices: logger is required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	return &Module{svc: &Service{mail: d.Mail, docs: d.Documents, pay: d.Payments, clock: d.Clock}, logger: d.Logger}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "prices" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	strict := api.NewStrictHandlerWithOptions(&Server{uc: m.svc}, nil, api.StrictHTTPServerOptions{
		RequestErrorHandlerFunc:  httpx.RequestError,
		ResponseErrorHandlerFunc: httpx.ResponseError(m.logger),
	})
	api.HandlerWithOptions(strict, api.StdHTTPServerOptions{
		BaseURL:          "/api",
		BaseRouter:       mux,
		Middlewares:      []api.MiddlewareFunc{mw.Append(httpx.MaxBody(4 << 10)).Generated()},
		ErrorHandlerFunc: httpx.RequestError,
	})
}

// UseCases is what the HTTP layer needs.
type UseCases interface {
	Products(ctx context.Context, sc scope.Scope, f Filter) (List, error)
	Product(ctx context.Context, sc scope.Scope, key string, months int) (Product, error)
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

func problem(err error) (int, apicommon.Problem, bool) {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return http.StatusUnauthorized, apicommon.NewProblem(http.StatusUnauthorized, "unauthenticated", ""), true
	case errors.Is(err, ErrNotFound):
		return http.StatusNotFound, apicommon.NewProblem(http.StatusNotFound, "not_found", ""), true
	case errors.Is(err, ErrInvalid):
		return http.StatusBadRequest, apicommon.NewProblem(http.StatusBadRequest, "bad_request", err.Error()), true
	}
	return 0, apicommon.Problem{}, false
}

func purchase(o Observation) api.Purchase {
	p := api.Purchase{Date: openapi_types.Date{Time: o.Day}, Merchant: o.Merchant, Shop: o.Shop.Name, Desc: o.Desc, Qty: o.Qty.String(),
		UnitPrice: o.UnitPrice.StringFixed(2), LineTotal: o.LineTotal.StringFixed(2),
		SourceKind: api.PurchaseSourceKind(o.SourceKind), SourceId: o.SourceID,
		Visibility: apicommon.Visibility(o.Visibility), IsMine: o.Mine}
	if o.BasePrice != nil {
		v, u := o.BasePrice.StringFixed(2), api.PurchaseBaseUnit(o.BaseUnit)
		p.BasePrice, p.BaseUnit = &v, &u
	}
	return p
}

func product(p Product, all bool) api.Product {
	out := api.Product{Key: p.Key, Name: p.Name, Group: api.ProductGroup(p.Group), Purchases: p.Purchases, Shops: p.Shops,
		Last: purchase(p.Last), FirstPrice: p.FirstPrice.StringFixed(2), FirstDate: openapi_types.Date{Time: p.FirstDay},
		Spend: p.Spend.StringFixed(2), YearlySpend: p.YearlySpend.StringFixed(2), Private: p.Private}
	if p.Previous != nil {
		pv := purchase(*p.Previous)
		out.Previous = &pv
	}
	if p.ChangePct != nil {
		v := p.ChangePct.StringFixed(1)
		out.ChangePct = &v
	}
	if p.PeriodChange != nil {
		v := p.PeriodChange.StringFixed(1)
		out.PeriodChangePct = &v
	}
	if p.Impact != nil {
		v := p.Impact.StringFixed(2)
		out.Impact = &v
	}
	if all {
		l := make([]api.Purchase, len(p.Observations))
		for i, o := range p.Observations {
			l[i] = purchase(o)
		}
		out.PurchasesList = &l
	}
	return out
}

func summary(sm Summary) api.Summary {
	out := api.Summary{From: openapi_types.Date{Time: sm.From}, Up: sm.Up, Down: sm.Down, Same: sm.Same, Basket: sm.Basket,
		BasketSpend: sm.BasketSpend.StringFixed(2), MinBasket: MinBasket}
	if sm.Inflation != nil {
		v := sm.Inflation.StringFixed(1)
		out.InflationPct = &v
	}
	return out
}

// ListPriceProducts implements api.StrictServerInterface.
func (s *Server) ListPriceProducts(ctx context.Context, req api.ListPriceProductsRequestObject) (api.ListPriceProductsResponseObject, error) {
	fail := func(err error) (api.ListPriceProductsResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.ListPriceProductsdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	f := Filter{}
	if req.Params.Q != nil {
		f.Query = *req.Params.Q
	}
	if req.Params.MinPurchases != nil {
		f.MinPurchases = *req.Params.MinPurchases
	}
	if req.Params.Months != nil {
		f.Months = *req.Params.Months
	}
	l, err := s.uc.Products(ctx, sc, f)
	if err != nil {
		return fail(err)
	}
	out := api.ListPriceProducts200JSONResponse{Items: make([]api.Product, len(l.Items))}
	out.Summaries.Everyday, out.Summaries.Other = summary(l.Everyday), summary(l.Other)
	for i, p := range l.Items {
		out.Items[i] = product(p, false)
	}
	return out, nil
}

// GetPriceProduct implements api.StrictServerInterface.
func (s *Server) GetPriceProduct(ctx context.Context, req api.GetPriceProductRequestObject) (api.GetPriceProductResponseObject, error) {
	fail := func(err error) (api.GetPriceProductResponseObject, error) {
		if st, b, ok := problem(err); ok {
			return api.GetPriceProductdefaultApplicationProblemPlusJSONResponse{StatusCode: st, Body: b}, nil
		}
		return nil, err
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return fail(err)
	}
	months := 0
	if req.Params.Months != nil {
		months = *req.Params.Months
	}
	p, err := s.uc.Product(ctx, sc, req.Params.Key, months)
	if err != nil {
		return fail(err)
	}
	return api.GetPriceProduct200JSONResponse(product(p, true)), nil
}

// RPC implements module.Module: lifeholder.prices.v1 next to /api/prices (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }
