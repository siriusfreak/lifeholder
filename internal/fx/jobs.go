package fx

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// SyncArgs copies new ECB fixings into fx_rates. Unscoped: the rates belong to nobody.
type SyncArgs struct {
	Force bool `json:"force,omitempty"`
}

// Kind implements river.JobArgs.
func (SyncArgs) Kind() string { return "fx.sync" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 6,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Minute}}
}

// Syncer is the part of Service the worker needs.
type Syncer interface {
	Sync(ctx context.Context, force bool) (SyncResult, error)
}

// SyncWorker runs SyncArgs.
type SyncWorker struct {
	river.WorkerDefaults[SyncArgs]
	svc    Syncer
	logger *slog.Logger
}

// Timeout implements river.Worker: one download and one upsert.
func (w *SyncWorker) Timeout(*river.Job[SyncArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *SyncWorker) Work(ctx context.Context, job *river.Job[SyncArgs]) error {
	res, err := w.svc.Sync(ctx, job.Args.Force)
	if err != nil {
		return jobs.Safe("ecb rates sync failed", err)
	}
	if !res.Skipped {
		w.logger.InfoContext(ctx, "fx: synced", "full", res.Full, "days", res.Days, "changed", res.Changed)
	}
	return nil
}

// dailyAt fires once a day at a local time.
type dailyAt struct {
	loc        *time.Location
	hour, mins int
}

// Next implements river.PeriodicSchedule.
func (d dailyAt) Next(t time.Time) time.Time {
	local := t.In(d.loc)
	c := time.Date(local.Year(), local.Month(), local.Day(), d.hour, d.mins, 0, 0, d.loc)
	if !c.After(t) {
		c = time.Date(local.Year(), local.Month(), local.Day()+1, d.hour, d.mins, 0, 0, d.loc)
	}
	return c
}

// periodicJobs: after the ECB's 16:00 CET publication, plus a morning catch-up; on start too (the
// first run loads the history; later starts skip the download while the store is current).
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	build := func() (river.JobArgs, *river.InsertOpts) { return SyncArgs{}, nil }
	return []*river.PeriodicJob{
		river.NewPeriodicJob(dailyAt{loc: loc, hour: 16, mins: 40}, build, &river.PeriodicJobOpts{RunOnStart: true}),
		river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 5}, build, nil),
	}
}
