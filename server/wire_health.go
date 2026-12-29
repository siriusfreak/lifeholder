package server

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/packs/de/health"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireHealth builds the health (Krankenkasse) module:
//   - kv: payroll/port.KVContributions (the Zusatzbeitrag watch);
//   - cal: the person's calendar events (healthCalendar over calendar.Service.Events) for the bonus
//     programme proposals;
//   - bookings: finance/port.Bookings (the bonus payout match);
//   - tasks: to-dos (tasks/port Creator + Closer).
//
// Its component registers Module.EventHandler() with the dispatcher (payroll.payslip_imported,
// calendar.synced, finance.transaction_imported). Module.Service() is health/port.BonusPayouts for tax.
func wireHealth(d wireDeps, kv payport.KVContributions, cal *calendar.Service, bookings finport.Bookings,
	tasks health.Tasks) (*health.Module, error) {
	deps := health.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, KV: kv, Bookings: bookings,
		Tasks: tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger}
	if cal != nil {
		deps.Calendar = healthCalendar{cal: cal}
	}
	return health.New(deps)
}

// healthCalendar is health.CalendarSource over the calendar module (the caller's own events).
type healthCalendar struct{ cal *calendar.Service }

func (a healthCalendar) CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]health.CalendarEvent, error) {
	evs, err := a.cal.Events(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]health.CalendarEvent, 0, len(evs))
	for _, e := range evs {
		if e.Status == "cancelled" {
			continue
		}
		out = append(out, health.CalendarEvent{Ref: e.ID, Summary: e.Summary, Day: e.StartDate})
	}
	return out, nil
}

var _ health.CalendarSource = healthCalendar{}
