package tax

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TripsRefreshArgs rebuilds one owner's trips register for one year (§9.38). It is queued with the
// purchase register's refresh (queueRefresh: bank sync, mail and document events, the nightly member
// run) and by the owner's «check now». Args carry ids and the year only (§9.2).
type TripsRefreshArgs struct {
	jobs.ScopedArgs
	Year  int  `json:"year"`
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (TripsRefreshArgs) Kind() string { return "tax.trips_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (TripsRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a TripsRefreshArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// TripsRefresher is the part of Service the worker needs.
type TripsRefresher interface {
	RefreshTrips(ctx context.Context, sc scope.Scope, year int) (TripRefreshStats, error)
}

// TripsRefreshWorker runs TripsRefreshArgs (the refresh takes a per-owner advisory lock).
type TripsRefreshWorker struct {
	river.WorkerDefaults[TripsRefreshArgs]
	svc    TripsRefresher
	logger *slog.Logger
}

// NewTripsRefreshWorker builds the worker.
func NewTripsRefreshWorker(svc TripsRefresher, logger *slog.Logger) *TripsRefreshWorker {
	return &TripsRefreshWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker.
func (w *TripsRefreshWorker) Timeout(*river.Job[TripsRefreshArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *TripsRefreshWorker) Work(ctx context.Context, job *river.Job[TripsRefreshArgs]) error {
	st, err := w.svc.RefreshTrips(ctx, job.Args.Scope(), job.Args.Year)
	if errors.Is(err, ErrUnsupported) {
		return nil
	}
	if err != nil {
		return jobs.Safe("tax: trips register refresh failed", err)
	}
	w.logger.InfoContext(ctx, "tax: trips register refreshed", "year", job.Args.Year, "trips", st.Trips,
		"costs", st.Costs, "applications", st.Applications, "moves", st.Moves, "pruned", st.Pruned)
	return nil
}
