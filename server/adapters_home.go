package server

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/forecast"
	"github.com/siriusfreak/lifeholder/internal/home"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// homeMoney is home.Money over finance's period summary: income and spending as finance counts them
// (internal transfers and duplicates excluded).
type homeMoney struct{ svc *finance.Service }

func (h homeMoney) Totals(ctx context.Context, s scope.Scope, whose home.Whose, from, to time.Time) (home.MonthTotals, error) {
	sum, err := h.svc.Summary(ctx, s, finance.ListScope(whose), from, to, finance.SummaryFilter{})
	if err != nil {
		return home.MonthTotals{}, err
	}
	return home.MonthTotals{Income: sum.Income, Spending: sum.Expenses.Abs()}, nil
}

// homeForecast is home.Forecast over the cashflow forecast and its net-worth timeline.
type homeForecast struct{ svc *forecast.Service }

func (h homeForecast) Balance(ctx context.Context, s scope.Scope, whose home.Whose, days int) (home.Series, error) {
	f, err := h.svc.Forecast(ctx, s, forecast.ListScope(whose), days)
	if err != nil {
		return home.Series{}, err
	}
	now := f.Now
	out := home.Series{Points: make([]home.Point, len(f.Total)), Now: &now, DueIn: f.DueIn, DueOut: f.DueOut}
	for i, p := range f.Total {
		out.Points[i] = home.Point{Date: p.Date, Amount: p.Balance}
	}
	// As the forecast page counts them: an account with a stale or drifting feed is not in the total,
	// and the card names it.
	for _, a := range f.Accounts {
		switch {
		case a.Balance == nil:
			out.Excluded++
		case a.FeedHealth != "":
			out.Unreliable = append(out.Unreliable, a.Name)
		default:
			out.Accounts++
		}
	}
	return out, nil
}

func (h homeForecast) NetWorth(ctx context.Context, s scope.Scope, whose home.Whose) (home.Series, error) {
	nw, err := h.svc.NetWorth(ctx, s, forecast.ListScope(whose))
	if err != nil {
		return home.Series{}, err
	}
	out := home.Series{Points: make([]home.Point, len(nw.Points)), Accounts: nw.BankAccounts + nw.BrokerAccounts, Excluded: nw.Excluded}
	for i, p := range nw.Points {
		out.Points[i] = home.Point{Date: p.Date, Amount: p.Total}
	}
	return out, nil
}

// homeSources is home.Sources over the same overview «Источники» reads (every source in view,
// background jobs included), so Home's line and that page never disagree.
type homeSources struct{ svc *syshealth.Service }

func (h homeSources) Sources(ctx context.Context, s scope.Scope) ([]home.Source, error) {
	o, err := h.svc.Overview(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]home.Source, len(o.Sources))
	for i, src := range o.Sources {
		out[i] = home.Source{Key: src.Key, Status: src.Status, LastSuccessAt: src.LastSuccessAt}
	}
	return out, nil
}

var (
	_ home.Money    = homeMoney{}
	_ home.Forecast = homeForecast{}
	_ home.Sources  = homeSources{}
)
