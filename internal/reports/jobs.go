package reports

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ReviewTaskArgs opens one member's review to-dos (Service.OpenReviewTasks) in their scope. Ids only.
type ReviewTaskArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ReviewTaskArgs) Kind() string { return "reports.review_task" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReviewTaskArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// ReviewTasker is the part of Service the worker needs.
type ReviewTasker interface {
	OpenReviewTasks(ctx context.Context, sc scope.Scope) (ReviewTaskRun, error)
}

// ReviewTaskWorker runs ReviewTaskArgs.
type ReviewTaskWorker struct {
	river.WorkerDefaults[ReviewTaskArgs]
	svc    ReviewTasker
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *ReviewTaskWorker) Timeout(*river.Job[ReviewTaskArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *ReviewTaskWorker) Work(ctx context.Context, job *river.Job[ReviewTaskArgs]) error {
	run, err := w.svc.OpenReviewTasks(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("review to-do failed", err)
	}
	w.logger.InfoContext(ctx, "reports: review to-dos", "created", len(run.Created))
	return nil
}

// ReviewTaskPeriodicArgs is the monthly run: one ReviewTaskArgs per member (foundation table users
// only). It also runs on start; the member's job does nothing after the first week of a month.
type ReviewTaskPeriodicArgs struct{}

// Kind implements river.JobArgs.
func (ReviewTaskPeriodicArgs) Kind() string { return "reports.review_task_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReviewTaskPeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// ReviewTaskPeriodicWorker fans out (ids only on the system path).
type ReviewTaskPeriodicWorker struct {
	river.WorkerDefaults[ReviewTaskPeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *ReviewTaskPeriodicWorker) Timeout(*river.Job[ReviewTaskPeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *ReviewTaskPeriodicWorker) Work(ctx context.Context, _ *river.Job[ReviewTaskPeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "reports: monthly review to-do per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ReviewTaskArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// monthlyAt fires on the first of every month at a local time.
type monthlyAt struct {
	loc        *time.Location
	hour, mins int
}

// Next implements river.PeriodicSchedule.
func (m monthlyAt) Next(t time.Time) time.Time {
	local := t.In(m.loc)
	c := time.Date(local.Year(), local.Month(), 1, m.hour, m.mins, 0, 0, m.loc)
	if !c.After(t) {
		c = time.Date(local.Year(), local.Month()+1, 1, m.hour, m.mins, 0, 0, m.loc)
	}
	return c
}

// reviewTaskPeriodic runs on the 1st at 08:15, after the morning bank syncs.
func reviewTaskPeriodic(loc *time.Location) *river.PeriodicJob {
	return river.NewPeriodicJob(monthlyAt{loc: loc, hour: 8, mins: 15},
		func() (river.JobArgs, *river.InsertOpts) { return ReviewTaskPeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
