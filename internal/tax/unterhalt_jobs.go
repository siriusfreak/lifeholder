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

// UnterhaltRefreshArgs re-detects one owner's transfers abroad and donations for one year. It is
// queued with every purchase register refresh (finance events, the nightly run), so it follows the
// owner's bookings without its own triggers. Ids and years only (§9.2).
type UnterhaltRefreshArgs struct {
	jobs.ScopedArgs
	Year  int  `json:"year"`
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (UnterhaltRefreshArgs) Kind() string { return "tax.unterhalt_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (UnterhaltRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a UnterhaltRefreshArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// UnterhaltRefresher is the part of Service the worker needs.
type UnterhaltRefresher interface {
	RefreshUnterhalt(ctx context.Context, sc scope.Scope, year int) (UnterhaltRefreshStats, error)
}

// UnterhaltRefreshWorker runs UnterhaltRefreshArgs (the refresh takes a per-owner advisory lock).
type UnterhaltRefreshWorker struct {
	river.WorkerDefaults[UnterhaltRefreshArgs]
	svc    UnterhaltRefresher
	logger *slog.Logger
}

// NewUnterhaltRefreshWorker builds the worker.
func NewUnterhaltRefreshWorker(svc UnterhaltRefresher, logger *slog.Logger) *UnterhaltRefreshWorker {
	return &UnterhaltRefreshWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker.
func (w *UnterhaltRefreshWorker) Timeout(*river.Job[UnterhaltRefreshArgs]) time.Duration {
	return 3 * time.Minute
}

// Work implements river.Worker.
func (w *UnterhaltRefreshWorker) Work(ctx context.Context, job *river.Job[UnterhaltRefreshArgs]) error {
	st, err := w.svc.RefreshUnterhalt(ctx, job.Args.Scope(), job.Args.Year)
	if errors.Is(err, ErrUnsupported) {
		return nil
	}
	if err != nil {
		return jobs.Safe("tax: unterhalt refresh failed", err)
	}
	// Counts only: no names, amounts or ids of private records in logs.
	w.logger.InfoContext(ctx, "tax: unterhalt register refreshed", "year", job.Args.Year, "payments", st.Payments,
		"donations", st.Donations, "pruned", st.Pruned)
	return nil
}
