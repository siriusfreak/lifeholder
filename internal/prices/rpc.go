package prices

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"github.com/shopspring/decimal"

	pricesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/prices/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/prices/v1/pricesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.prices.v1.PriceService for the web app (ARCH-V2 §7.3, Этап 3): the same
// use cases as the REST Server, which stays until the web app has moved over.
type RPCServer struct{ uc UseCases }

var _ pricesv1connect.PriceServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds PriceService to s.
func (s *RPCServer) Register(server *connect.Server) {
	pricesv1connect.RegisterPriceServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

func eur(d decimal.Decimal) *commonv1.Money { return pmoney.ToProto(pmoney.New(d.Round(2), "EUR")) }

func optionalEUR(d *decimal.Decimal) *commonv1.Money {
	if d == nil {
		return nil
	}
	return eur(*d)
}

// pctString is a percentage as REST writes it: one decimal.
func pctString(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.StringFixed(1)
	return &s
}

func purchaseToProto(o Observation) *pricesv1.Purchase {
	p := &pricesv1.Purchase{Date: clock.FormatDate(o.Day), Merchant: o.Merchant, Shop: o.Shop.Name, Desc: o.Desc, Qty: o.Qty.String(),
		UnitPrice: eur(o.UnitPrice), LineTotal: eur(o.LineTotal), SourceKind: protoconv.Of[pricesv1.PurchaseSourceKind](o.SourceKind),
		SourceId: o.SourceID.String(), Visibility: scope.VisibilityToProto(o.Visibility), IsMine: o.Mine}
	if o.BasePrice != nil {
		u := protoconv.Of[pricesv1.BaseUnit](string(o.BaseUnit))
		p.BasePrice, p.BaseUnit = eur(*o.BasePrice), &u
	}
	return p
}

func productToProto(p Product, all bool) *pricesv1.Product {
	out := &pricesv1.Product{Key: p.Key, Name: p.Name, Group: protoconv.Of[pricesv1.ProductGroup](p.Group), Purchases: int32(p.Purchases),
		Shops: p.Shops, Last: purchaseToProto(p.Last), FirstPrice: eur(p.FirstPrice), FirstDate: clock.FormatDate(p.FirstDay),
		Spend: eur(p.Spend), YearlySpend: eur(p.YearlySpend), Private: p.Private, ChangePct: pctString(p.ChangePct),
		PeriodChangePct: pctString(p.PeriodChange), Impact: optionalEUR(p.Impact)}
	if p.Previous != nil {
		out.Previous = purchaseToProto(*p.Previous)
	}
	if all {
		out.PurchasesList = make([]*pricesv1.Purchase, len(p.Observations))
		for i, o := range p.Observations {
			out.PurchasesList[i] = purchaseToProto(o)
		}
	}
	return out
}

func summaryToProto(sm Summary) *pricesv1.Summary {
	return &pricesv1.Summary{From: clock.FormatDate(sm.From), Up: int32(sm.Up), Down: int32(sm.Down), Same: int32(sm.Same),
		InflationPct: pctString(sm.Inflation), Basket: int32(sm.Basket), BasketSpend: eur(sm.BasketSpend), MinBasket: MinBasket}
}

// ListPriceProducts implements pricesv1connect.PriceServiceHandler.
func (s *RPCServer) ListPriceProducts(ctx context.Context, req *pricesv1.ListPriceProductsRequest) (*pricesv1.ListPriceProductsResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	l, err := s.uc.Products(ctx, sc, Filter{Query: req.GetQ(), MinPurchases: int(req.GetMinPurchases()), Months: int(req.GetMonths())})
	if err != nil {
		return nil, rpcError(err)
	}
	out := &pricesv1.ListPriceProductsResponse{Items: make([]*pricesv1.Product, len(l.Items)),
		Summaries: &pricesv1.Summaries{Everyday: summaryToProto(l.Everyday), Other: summaryToProto(l.Other)}}
	for i, p := range l.Items {
		out.Items[i] = productToProto(p, false)
	}
	return out, nil
}

// GetPriceProduct implements pricesv1connect.PriceServiceHandler.
func (s *RPCServer) GetPriceProduct(ctx context.Context, req *pricesv1.GetPriceProductRequest) (*pricesv1.GetPriceProductResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	p, err := s.uc.Product(ctx, sc, req.GetKey(), int(req.GetMonths()))
	if err != nil {
		return nil, rpcError(err)
	}
	return &pricesv1.GetPriceProductResponse{Product: productToProto(p, true)}, nil
}
