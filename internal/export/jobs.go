package export

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// BuildArgs builds one run's archive in its member's scope. Ids only (§9.2).
type BuildArgs struct {
	jobs.ScopedArgs
	RunID uuid.UUID `json:"run_id"`
}

// Kind implements river.JobArgs.
func (BuildArgs) Kind() string { return "export.build" }

// InsertOpts implements river.JobArgsWithInsertOpts: low priority on the default queue (no LLM, no
// external call); one retry, for a crash mid-build (the retry starts over).
func (BuildArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 2, Priority: 4,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Builder is the part of Service the build worker needs.
type Builder interface {
	Build(ctx context.Context, sc scope.Scope, id uuid.UUID) error
}

// BuildWorker runs BuildArgs.
type BuildWorker struct {
	river.WorkerDefaults[BuildArgs]
	svc Builder
}

// Timeout implements river.Worker: below River's stuck-job rescue, so a build is never run twice at once.
func (w *BuildWorker) Timeout(*river.Job[BuildArgs]) time.Duration { return buildTimeout }

// Work implements river.Worker.
func (w *BuildWorker) Work(ctx context.Context, job *river.Job[BuildArgs]) error {
	if err := w.svc.Build(ctx, job.Args.Scope(), job.Args.RunID); err != nil {
		return jobs.Safe("export build failed", err)
	}
	return nil
}

// ExpireArgs ends one member's due runs.
type ExpireArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ExpireArgs) Kind() string { return "export.expire" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ExpireArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Expirer is the part of Service the expiry worker needs.
type Expirer interface {
	Expire(ctx context.Context, sc scope.Scope) (ExpireResult, error)
}

// ExpireWorker runs ExpireArgs.
type ExpireWorker struct {
	river.WorkerDefaults[ExpireArgs]
	svc    Expirer
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *ExpireWorker) Timeout(*river.Job[ExpireArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *ExpireWorker) Work(ctx context.Context, job *river.Job[ExpireArgs]) error {
	res, err := w.svc.Expire(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("export expiry failed", err)
	}
	if res.Expired+res.Stale+res.Purged > 0 {
		w.logger.InfoContext(ctx, "export: runs ended", "expired", res.Expired, "stale", res.Stale, "purged", res.Purged)
	}
	return nil
}

// PeriodicArgs is the hourly fan-out (and on start): one ExpireArgs per member with a due run only, so
// a start with nothing due enqueues nothing.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "export.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Minute}}
}

// PeriodicWorker fans out.
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// fanOutQuery reads (owner_id, household_id) and the granted non-content columns only.
const fanOutQuery = `SELECT DISTINCT owner_id, owner_id, household_id FROM export_runs
	WHERE (status = 'done' AND expires_at <= now())
	   OR (status = 'running' AND started_at < now() - interval '1 hour')
	   OR (status = 'queued' AND created_at < now() - interval '1 day')
	   OR (status IN ('failed', 'expired') AND coalesce(finished_at, created_at) < now() - interval '30 days')`

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "export: end due runs per member", fanOutQuery,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ExpireArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// hourly fires at a fixed minute of every hour.
type hourly struct{ minute int }

// Next implements river.PeriodicSchedule.
func (h hourly) Next(t time.Time) time.Time {
	c := t.Truncate(time.Hour).Add(time.Duration(h.minute) * time.Minute)
	if !c.After(t) {
		c = c.Add(time.Hour)
	}
	return c
}

func periodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(hourly{minute: 41},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}
