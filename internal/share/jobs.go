package share

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// ExpireArgs runs one creator's expiry (Service.Expire) in their scope. Ids only (§9.2).
type ExpireArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ExpireArgs) Kind() string { return "share.expire" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ExpireArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Expirer is the part of Service the worker needs.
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
func (w *ExpireWorker) Timeout(*river.Job[ExpireArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *ExpireWorker) Work(ctx context.Context, job *river.Job[ExpireArgs]) error {
	res, err := w.svc.Expire(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("share expiry failed", err)
	}
	if res.Expired > 0 || res.Purged > 0 {
		w.logger.InfoContext(ctx, "share: links expired", "expired", res.Expired, "purged", res.Purged)
	}
	return nil
}

// PeriodicArgs is the hourly run: one ExpireArgs per creator with a link past its expiry, one that
// ended more than a year ago, or one still owing its to-do. It also runs on start.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "share.periodic" }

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

// fanOutQuery reads only (owner_id, household_id) and the granted columns. todo_pending catches up a
// creator whose to-do failed after the link was already revoked.
const fanOutQuery = `SELECT DISTINCT owner_id, owner_id, household_id FROM share_bundles
	WHERE (revoked_at IS NULL AND expires_at <= now()) OR revoked_at < now() - interval '365 days' OR todo_pending`

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "share: expire links per creator", fanOutQuery,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ExpireArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// hourly fires at a fixed minute of every hour: a link is closed at most an hour after its expiry
// by the job — the link itself refuses from the expiry second on.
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
	return []*river.PeriodicJob{river.NewPeriodicJob(hourly{minute: 23},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}
