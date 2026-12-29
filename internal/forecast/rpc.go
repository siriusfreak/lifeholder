package forecast

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	forecastv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/forecast/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/forecast/v1/forecastv1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is the ForecastService of the web app (ARCH-V2 R0.6): the same use cases as the REST
// Server, which stays until the web app has run on this for two weeks.
type RPCServer struct{ uc UseCases }

var _ forecastv1connect.ForecastServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// eur is the currency of every amount the forecast computes; an account's own figures are in the
// account's currency.
const eur = "EUR"

// rpcError gives a use case's error its catalogue code, the code REST's problem answers with.
func rpcError(err error) error {
	switch {
	case errors.Is(err, scope.ErrMissing):
		return apperr.New(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, "").WithCause(err)
	case errors.Is(err, ErrNotFound):
		return apperr.NotFound.WithCause(err)
	case errors.Is(err, ErrInvalid):
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return err
}

func listScope(v commonv1.ListScope) (ListScope, error) {
	ls, err := scope.ListScopeFromProto(v)
	if err != nil {
		return "", apperr.Under("scope", err)
	}
	if ls == "" {
		return ListAll, nil
	}
	return ListScope(ls), nil
}

// GetForecast implements forecastv1connect.ForecastServiceHandler.
func (s *RPCServer) GetForecast(ctx context.Context, req *forecastv1.GetForecastRequest) (*forecastv1.GetForecastResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ls, err := listScope(req.GetScope())
	if err != nil {
		return nil, err
	}
	days := DefaultHorizon
	if req.Days != nil {
		days = int(req.GetDays())
	}
	f, err := s.uc.Forecast(ctx, sc, ls, days)
	if err != nil {
		return nil, rpcError(err)
	}
	return forecastToProto(f, sc), nil
}

// GetNetWorth implements forecastv1connect.ForecastServiceHandler.
func (s *RPCServer) GetNetWorth(ctx context.Context, req *forecastv1.GetNetWorthRequest) (*forecastv1.GetNetWorthResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	ls, err := listScope(req.GetScope())
	if err != nil {
		return nil, err
	}
	nw, err := s.uc.NetWorth(ctx, sc, ls)
	if err != nil {
		return nil, rpcError(err)
	}
	out := &forecastv1.GetNetWorthResponse{Points: make([]*forecastv1.NetWorthPoint, len(nw.Points)),
		BankAccounts: int32(nw.BankAccounts), BrokerAccounts: int32(nw.BrokerAccounts), Estimated: nw.Estimated}
	for i, p := range nw.Points {
		out.Points[i] = &forecastv1.NetWorthPoint{Date: clock.FormatDate(p.Date), Bank: moneyOf(p.Bank, eur), Broker: moneyOf(p.Broker, eur),
			Total: moneyOf(p.Total, eur)}
	}
	return out, nil
}

// SetThreshold implements forecastv1connect.ForecastServiceHandler.
func (s *RPCServer) SetThreshold(ctx context.Context, req *forecastv1.SetThresholdRequest) (*forecastv1.SetThresholdResponse, error) {
	sc, err := scope.Require(ctx)
	if err != nil {
		return nil, rpcError(err)
	}
	id, err := uuid.Parse(req.GetAccountId())
	if err != nil {
		return nil, apperr.Field("account_id", "string.uuid", "must be a UUID")
	}
	low, err := money.OptionalFromProto(req.GetLowBalance())
	if err != nil {
		return nil, apperr.Under("low_balance", err)
	}
	var d *decimal.Decimal
	if low != nil {
		d = &low.Amount
	}
	if err := s.uc.SetThreshold(ctx, sc, id, d); err != nil {
		return nil, rpcError(err)
	}
	return &forecastv1.SetThresholdResponse{}, nil
}

// amt is d in currency as the REST API writes it: rounded to cents.
func moneyOf(d decimal.Decimal, currency string) *commonv1.Money {
	return money.ToProto(money.New(d.Round(2), currency))
}

func optionalAmt(d *decimal.Decimal, currency string) *commonv1.Money {
	if d == nil {
		return nil
	}
	return moneyOf(*d, currency)
}

func optionalDay(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := clock.FormatDate(*t)
	return &s
}

func optionalID(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

// accountCurrency is an account's currency as Money writes it; unknown is euros.
func accountCurrency(c string) string {
	c = strings.ToUpper(strings.TrimSpace(c))
	if len(c) != 3 {
		return eur
	}
	return c
}

func pointsToProto(ps []Point, currency string) []*forecastv1.Point {
	out := make([]*forecastv1.Point, len(ps))
	for i, p := range ps {
		out[i] = &forecastv1.Point{Date: clock.FormatDate(p.Date), Balance: moneyOf(p.Balance, currency)}
	}
	return out
}

func forecastToProto(f Forecast, sc scope.Scope) *forecastv1.GetForecastResponse {
	out := &forecastv1.GetForecastResponse{Today: clock.FormatDate(f.Today), Until: clock.FormatDate(f.Until), In: moneyOf(f.In, eur),
		Out: moneyOf(f.Out, eur), Now: moneyOf(f.Now, eur), DueIn: moneyOf(f.DueIn, eur), DueOut: moneyOf(f.DueOut, eur),
		Accounts: []*forecastv1.AccountForecast{}, Total: pointsToProto(f.Total, eur), Items: []*forecastv1.Item{},
		Warnings: []*forecastv1.Warning{}, Yearly: &forecastv1.Yearly{Items: []*forecastv1.YearlyPayment{},
			Monthly: moneyOf(f.Yearly.Monthly, eur), Needed: moneyOf(f.Yearly.Needed, eur)}}
	currencies := map[uuid.UUID]string{}
	for _, a := range f.Accounts {
		ccy := accountCurrency(a.Currency)
		currencies[a.ID] = ccy
		x := &forecastv1.AccountForecast{Id: a.ID.String(), Name: a.Name, BankName: a.BankName, IbanTail: a.IBANTail, Kind: a.Kind,
			Currency: a.Currency, IsShared: a.Shared, IsMine: a.OwnerID == sc.UserID, ThresholdSet: a.ThresholdSet,
			Balance: optionalAmt(a.Balance, ccy), BalanceAt: optionalDay(a.BalanceAt), Threshold: optionalAmt(a.Threshold, ccy),
			End: moneyOf(a.End, ccy), Min: moneyOf(a.Min, ccy), MinOn: clock.FormatDate(a.MinOn), Points: pointsToProto(a.Points, ccy),
			Now: optionalAmt(a.Now, ccy)}
		if len(a.Points) == 0 {
			x.MinOn = clock.FormatDate(f.Today)
		}
		if a.FeedHealth != "" {
			h, _ := protoconv.Enum[forecastv1.FeedHealth](a.FeedHealth)
			x.FeedHealth = &h
		}
		out.Accounts = append(out.Accounts, x)
	}
	for _, it := range f.Items {
		kind, _ := protoconv.Enum[forecastv1.ItemKind](it.Kind)
		x := &forecastv1.Item{Date: clock.FormatDate(it.Date), AccountId: optionalID(it.AccountID), Amount: moneyOf(it.Amount, eur), Kind: kind,
			Label: it.Label, IsShared: it.Shared, IsMine: it.OwnerID == sc.UserID, Estimated: it.Estimated,
			AmountUnknown: it.AmountUnknown, Overdue: it.Overdue, TotalEffect: optionalAmt(it.TotalEffect, eur)}
		if it.SourceKind != "" {
			k, id := it.SourceKind, it.SourceID.String()
			x.SourceKind, x.SourceId = &k, &id
		}
		out.Items = append(out.Items, x)
	}
	for _, w := range f.Warnings {
		ccy := currencies[w.AccountID]
		if ccy == "" {
			ccy = eur
		}
		out.Warnings = append(out.Warnings, &forecastv1.Warning{AccountId: w.AccountID.String(), Name: w.Name, Date: clock.FormatDate(w.Date),
			Balance: moneyOf(w.Balance, ccy), Threshold: moneyOf(w.Threshold, ccy), Min: moneyOf(w.Min, ccy), MinOn: clock.FormatDate(w.MinOn)})
	}
	for _, y := range f.Yearly.Items {
		cadence, _ := protoconv.Enum[forecastv1.Cadence](y.Cadence)
		out.Yearly.Items = append(out.Yearly.Items, &forecastv1.YearlyPayment{SubscriptionId: y.SubscriptionID.String(), Name: y.Name,
			Category: y.Category, Cadence: cadence, AccountId: optionalID(y.AccountID), IsShared: y.Shared,
			IsMine: y.OwnerID == sc.UserID, Amount: moneyOf(y.Amount, eur), PerYear: moneyOf(y.PerYear, eur), Monthly: moneyOf(y.Monthly, eur),
			NextCharge: optionalDay(y.NextCharge), MonthsLeft: int32(y.MonthsLeft), Needed: moneyOf(y.Needed, eur)})
	}
	return out
}
