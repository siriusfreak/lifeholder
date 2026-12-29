package server

import (
	"github.com/siriusfreak/lifeholder/internal/tasks"
)

// wireTasks builds the tasks module. causes links rule-made tasks to their trigger event; pass
// pipelines.Causes{} (it satisfies internal/pipelines/port.Causes). The module's Service() is the
// tasks/port.Creator other modules (tax deadlines) take. docs feeds the documents → tasks sync
// (taskDocumentSource) and upcoming the deadlines list (subscriptions, tax; late-bound). finance is
// built later: its component hands its bookings to the Rundfunkbeitrag check with UseBookings.
func wireTasks(d wireDeps, causes tasks.Causes, docs tasks.DocumentSource, upcoming ...tasks.UpcomingSource) (*tasks.Module, error) {
	return tasks.New(tasks.Deps{DB: d.Pools.ScopedOnly(), Publisher: d.Publisher, Causes: causes,
		Clock: clockFunc(d.Now), Logger: d.Logger, Documents: docs, Upcoming: upcoming,
		System: d.Pools.ForModule(), Jobs: d.Jobs, Location: d.Loc, Planner: d.Planner,
		Regions: d.Regions})
}
