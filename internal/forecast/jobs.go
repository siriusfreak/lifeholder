package forecast

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckArgs runs one member's low-balance check (Service.CheckAlerts) in their scope. Ids only.
type CheckArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (CheckArgs) Kind() string { return "forecast.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// Checker is the part of Service the worker needs.
type Checker interface {
	CheckAlerts(ctx context.Context, sc scope.Scope) (AlertRun, error)
}

// CheckWorker runs CheckArgs.
type CheckWorker struct {
	river.WorkerDefaults[CheckArgs]
	svc    Checker
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *CheckWorker) Timeout(*river.Job[CheckArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *CheckWorker) Work(ctx context.Context, job *river.Job[CheckArgs]) error {
	run, err := w.svc.CheckAlerts(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("forecast check failed", err)
	}
	w.logger.InfoContext(ctx, "forecast: checked", "accounts", run.Accounts, "opened", run.Opened, "closed", run.Closed)
	return nil
}

// CheckPeriodicArgs is the daily run: one CheckArgs per member (foundation tables only, §9.7: a
// member without accounts gets an empty, cheap forecast). It also runs on start.
type CheckPeriodicArgs struct{}

// Kind implements river.JobArgs.
func (CheckPeriodicArgs) Kind() string { return "forecast.check_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckPeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// CheckPeriodicWorker fans out (ids only on the system path).
type CheckPeriodicWorker struct {
	river.WorkerDefaults[CheckPeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *CheckPeriodicWorker) Timeout(*river.Job[CheckPeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *CheckPeriodicWorker) Work(ctx context.Context, _ *river.Job[CheckPeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "forecast: daily low-balance check per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return CheckArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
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

// checkPeriodic runs after the morning bank syncs and the salary matching (07:40).
func checkPeriodic(loc *time.Location) *river.PeriodicJob {
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 55},
		func() (river.JobArgs, *river.InsertOpts) { return CheckPeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
