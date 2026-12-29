package server

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/forecast"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireForecast builds the forecast module (roadmap #15, §9.22) from the other modules' read
// ports, all called in the caller's scope: finance (balances, open invoices, bookings, feed health), payroll
// (salary matches), subscriptions (next charges), invest (valuations), identity (history start)
// and the documents adapter below (Vorauszahlungsbescheide), receivables (expected inflows, §9.28). tasks opens and closes the
// «мало денег на счёте» to-dos.
func wireForecast(d wireDeps, fin finport.ForecastReader, health finport.FeedHealth, bookings finport.Bookings, salary payport.Salary,
	subs subport.Planner, valuations investport.ValuationReader, docs *documents.Service, tasksSvc forecast.Tasks,
	recv recport.Reader) (*forecast.Module, error) {
	return forecast.New(forecast.Deps{DB: d.Pools.ForModule(), Jobs: d.Jobs, Tasks: tasksSvc, Location: d.Loc,
		Clock: clockFunc(d.Now), Logger: d.Logger, Regions: d.Regions,
		Sources: forecast.Sources{Finance: fin, Health: health, Bookings: bookings, Salary: salary, Subscriptions: subs,
			Prepayments: forecastPrepayments{docs: docs}, Valuations: valuations, HistoryStart: d.HistoryStart,
			Receivables: recv}})
}

// forecastPrepayments is forecast.PrepaymentSource: the Vorauszahlungsbescheide visible to the
// caller, recognised the way the documents → tasks sync does.
type forecastPrepayments struct{ docs *documents.Service }

func (a forecastPrepayments) PrepaymentNotices(ctx context.Context, s scope.Scope) ([]forecast.PrepaymentNotice, error) {
	docs, err := a.docs.DeadlineDocuments(ctx, s, false)
	if err != nil {
		return nil, err
	}
	var out []forecast.PrepaymentNotice
	for _, d := range docs {
		years, ok := tasks.PrepaymentYears(toTaskDocument(d))
		if !ok || len(years) == 0 {
			continue
		}
		out = append(out, forecast.PrepaymentNotice{DocumentID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Years: years})
	}
	return out, nil
}

var _ forecast.PrepaymentSource = forecastPrepayments{}
