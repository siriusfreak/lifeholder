package forecast

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/forecast/api"
	"github.com/siriusfreak/lifeholder/sdk/apicommon"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// UseCases is what the HTTP layer needs from Service.
type UseCases interface {
	Forecast(ctx context.Context, sc scope.Scope, ls ListScope, horizon int) (Forecast, error)
	NetWorth(ctx context.Context, sc scope.Scope, ls ListScope) (NetWorth, error)
	SetThreshold(ctx context.Context, sc scope.Scope, accountID uuid.UUID, low *decimal.Decimal) error
}

// Server implements the generated strict server.
type Server struct{ uc UseCases }

var _ api.StrictServerInterface = (*Server)(nil)

// NewServer builds the HTTP adapter.
func NewServer(uc UseCases) *Server { return &Server{uc: uc} }

// Mount registers the forecast routes under /api on mux behind mw plus a body limit.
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

type problemResponse struct {
	status int
	body   apicommon.Problem
}

func problem(err error) (problemResponse, bool) {
	p := func(status int, code, detail string) (problemResponse, bool) {
		return problemResponse{status, apicommon.NewProblem(status, code, detail)}, true
	}
	switch {
	case errors.Is(err, scope.ErrMissing):
		return p(http.StatusUnauthorized, "unauthenticated", "")
	case errors.Is(err, ErrNotFound):
		return p(http.StatusNotFound, "not_found", "")
	case errors.Is(err, ErrInvalid):
		return p(http.StatusBadRequest, "bad_request", err.Error())
	}
	return problemResponse{}, false
}

func amt(d decimal.Decimal) string { return d.StringFixed(2) }

func date(t time.Time) openapi_types.Date { return openapi_types.Date{Time: t} }

// GetForecast implements api.StrictServerInterface.
func (s *Server) GetForecast(ctx context.Context, req api.GetForecastRequestObject) (api.GetForecastResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		ls := ListAll
		if req.Params.Scope != nil {
			ls = ListScope(*req.Params.Scope)
		}
		days := DefaultHorizon
		if req.Params.Days != nil {
			days = *req.Params.Days
		}
		var f Forecast
		if f, err = s.uc.Forecast(ctx, sc, ls, days); err == nil {
			return api.GetForecast200JSONResponse(forecastToAPI(f, sc)), nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetForecastdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

func forecastToAPI(f Forecast, sc scope.Scope) api.Forecast {
	out := api.Forecast{Today: date(f.Today), Until: date(f.Until), In: amt(f.In), Out: amt(f.Out), Now: amt(f.Now),
		DueIn: amt(f.DueIn), DueOut: amt(f.DueOut),
		Accounts: []api.AccountForecast{}, Total: points(f.Total), Items: []api.Item{}, Warnings: []api.Warning{},
		Yearly: api.Yearly{Items: []api.YearlyPayment{}, Monthly: amt(f.Yearly.Monthly), Needed: amt(f.Yearly.Needed)}}
	for _, a := range f.Accounts {
		x := api.AccountForecast{Id: a.ID, Name: a.Name, BankName: a.BankName, IbanTail: a.IBANTail, Kind: a.Kind,
			Currency: a.Currency, IsShared: a.Shared, IsMine: a.OwnerID == sc.UserID, ThresholdSet: a.ThresholdSet,
			End: amt(a.End), Min: amt(a.Min), MinOn: date(a.MinOn), Points: points(a.Points)}
		if a.Balance != nil {
			b := amt(*a.Balance)
			x.Balance = &b
		}
		if a.Now != nil {
			n := amt(*a.Now)
			x.Now = &n
		}
		if len(a.Points) == 0 {
			x.MinOn = date(f.Today)
		}
		if a.FeedHealth != "" {
			h := api.AccountForecastFeedHealth(a.FeedHealth)
			x.FeedHealth = &h
		}
		if a.BalanceAt != nil {
			d := date(*a.BalanceAt)
			x.BalanceAt = &d
		}
		if a.Threshold != nil {
			t := amt(*a.Threshold)
			x.Threshold = &t
		}
		out.Accounts = append(out.Accounts, x)
	}
	for _, it := range f.Items {
		x := api.Item{Date: date(it.Date), AccountId: it.AccountID, Amount: amt(it.Amount), Kind: api.ItemKind(it.Kind),
			Label: it.Label, IsShared: it.Shared, IsMine: it.OwnerID == sc.UserID, Estimated: it.Estimated,
			AmountUnknown: it.AmountUnknown, Overdue: it.Overdue}
		if it.SourceKind != "" {
			k, id := it.SourceKind, it.SourceID
			x.SourceKind, x.SourceId = &k, &id
		}
		out.Items = append(out.Items, x)
	}
	for _, w := range f.Warnings {
		out.Warnings = append(out.Warnings, api.Warning{AccountId: w.AccountID, Name: w.Name, Date: date(w.Date),
			Balance: amt(w.Balance), Threshold: amt(w.Threshold), Min: amt(w.Min), MinOn: date(w.MinOn)})
	}
	for _, y := range f.Yearly.Items {
		x := api.YearlyPayment{SubscriptionId: y.SubscriptionID, Name: y.Name, Category: y.Category,
			Cadence: api.YearlyPaymentCadence(y.Cadence), AccountId: y.AccountID, IsShared: y.Shared,
			IsMine: y.OwnerID == sc.UserID, Amount: amt(y.Amount), PerYear: amt(y.PerYear), Monthly: amt(y.Monthly),
			MonthsLeft: y.MonthsLeft, Needed: amt(y.Needed)}
		if y.NextCharge != nil {
			d := date(*y.NextCharge)
			x.NextCharge = &d
		}
		out.Yearly.Items = append(out.Yearly.Items, x)
	}
	return out
}

func points(ps []Point) []api.Point {
	out := make([]api.Point, len(ps))
	for i, p := range ps {
		out[i] = api.Point{Date: date(p.Date), Balance: amt(p.Balance)}
	}
	return out
}

// GetNetWorth implements api.StrictServerInterface.
func (s *Server) GetNetWorth(ctx context.Context, req api.GetNetWorthRequestObject) (api.GetNetWorthResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		ls := ListAll
		if req.Params.Scope != nil {
			ls = ListScope(*req.Params.Scope)
		}
		var nw NetWorth
		if nw, err = s.uc.NetWorth(ctx, sc, ls); err == nil {
			out := api.GetNetWorth200JSONResponse{Points: []api.NetWorthPoint{}, BankAccounts: nw.BankAccounts,
				BrokerAccounts: nw.BrokerAccounts, Estimated: nw.Estimated}
			for _, p := range nw.Points {
				out.Points = append(out.Points, api.NetWorthPoint{Date: date(p.Date), Bank: amt(p.Bank), Broker: amt(p.Broker),
					Total: amt(p.Total)})
			}
			return out, nil
		}
	}
	if pr, ok := problem(err); ok {
		return api.GetNetWorthdefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}

// SetForecastThreshold implements api.StrictServerInterface.
func (s *Server) SetForecastThreshold(ctx context.Context, req api.SetForecastThresholdRequestObject) (api.SetForecastThresholdResponseObject, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var low *decimal.Decimal
		if req.Body == nil {
			err = ErrInvalid
		} else if req.Body.LowBalance != nil {
			var d decimal.Decimal
			if d, err = decimal.NewFromString(*req.Body.LowBalance); err != nil {
				err = errors.Join(ErrInvalid, err)
			}
			low = &d
		}
		if err == nil {
			if err = s.uc.SetThreshold(ctx, sc, req.Id, low); err == nil {
				return api.SetForecastThreshold204Response{}, nil
			}
		}
	}
	if pr, ok := problem(err); ok {
		return api.SetForecastThresholddefaultApplicationProblemPlusJSONResponse{StatusCode: pr.status, Body: pr.body}, nil
	}
	return nil, err
}
