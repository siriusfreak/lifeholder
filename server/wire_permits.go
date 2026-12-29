package server

import (
	"context"
	"time"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	"github.com/siriusfreak/lifeholder/internal/documents"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/permits"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wirePermits builds the identity documents and permits module (§9.40):
//   - docs: the member's own extracted identity documents (permitDocuments over
//     documents.Service.IdentityDocuments) for the proposals;
//   - cal: the member's calendar events (permitCalendar over calendar.Service.Events) for the trips abroad;
//   - rv: payroll/port.KVContributions (months with a pension contribution on the own payslips);
//   - tasks: to-dos (tasks/port Creator + Closer).
//
// Its component registers Module.EventHandler() with the dispatcher (document.extracted, calendar.synced,
// payroll.payslip_imported).
func wirePermits(d wireDeps, docs *documents.Service, cal *calendar.Service, rv payport.KVContributions,
	tasks permits.Tasks) (*permits.Module, error) {
	deps := permits.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, RV: rv, Tasks: tasks,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger,
		Law: regimes.FromPacks[residencelaw.Law](d.Packs), Regions: d.Regions}
	if docs != nil {
		deps.Documents = permitDocuments{docs: docs}
	}
	if cal != nil {
		deps.Calendar = permitCalendar{cal: cal}
	}
	return permits.New(deps)
}

// permitDocuments is permits.DocumentSource over the documents module (the caller's own documents).
type permitDocuments struct{ docs *documents.Service }

func (a permitDocuments) IdentityDocuments(ctx context.Context, s scope.Scope) ([]permits.SourceDocument, error) {
	ds, err := a.docs.IdentityDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]permits.SourceDocument, 0, len(ds))
	for _, x := range ds {
		out = append(out, permits.SourceDocument{ID: x.ID, Title: x.Title, Issuer: x.Issuer, Date: x.Date, Text: x.Text})
	}
	return out, nil
}

// permitCalendar is permits.CalendarSource over the calendar module (the caller's own events).
type permitCalendar struct{ cal *calendar.Service }

func (a permitCalendar) CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]permits.CalendarEvent, error) {
	evs, err := a.cal.Events(ctx, s, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]permits.CalendarEvent, 0, len(evs))
	for _, e := range evs {
		if e.Status == "cancelled" {
			continue
		}
		out = append(out, permits.CalendarEvent{Ref: e.ID, Summary: e.Summary, Location: e.Location, Start: e.StartDate, End: e.EndDate})
	}
	return out, nil
}

var (
	_ permits.DocumentSource = permitDocuments{}
	_ permits.CalendarSource = permitCalendar{}
)
