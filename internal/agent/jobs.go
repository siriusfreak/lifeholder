package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ScheduleTickArgs is the periodic look for due schedules (every minute): one ScheduledRunArgs per
// schedule whose next run has come, in its owner's scope.
type ScheduleTickArgs struct{}

// Kind implements river.JobArgs.
func (ScheduleTickArgs) Kind() string { return "agent.schedule_tick" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ScheduleTickArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// ScheduledRunArgs runs one schedule (Service.RunScheduled) in its owner's scope. Ids only (§9.2).
type ScheduledRunArgs struct {
	jobs.ScopedArgs
	ScheduleID uuid.UUID `json:"schedule_id"`
}

// Kind implements river.JobArgs.
func (ScheduledRunArgs) Kind() string { return "agent.scheduled_run" }

// InsertOpts implements river.JobArgsWithInsertOpts: one run of a schedule at a time, never
// retried (a failed run is history; the next one comes on schedule).
func (ScheduledRunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true,
		ByState: []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
			rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// ScheduleTickWorker fans the due schedules out.
type ScheduleTickWorker struct {
	river.WorkerDefaults[ScheduleTickArgs]
	db  jobs.SystemDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *ScheduleTickWorker) Timeout(*river.Job[ScheduleTickArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *ScheduleTickWorker) Work(ctx context.Context, _ *river.Job[ScheduleTickArgs]) error {
	// A paused schedule has no next run, except once after «Запустить сейчас».
	_, err := jobs.FanOut(ctx, w.db, w.ins, "agent: due schedules",
		`SELECT id, owner_id, household_id FROM agent_schedules WHERE next_run_at <= now()`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ScheduledRunArgs{ScopedArgs: jobs.Scoped(t.Scope), ScheduleID: t.ID}, nil
		})
	return err
}

// ScheduledRunWorker runs ScheduledRunArgs.
type ScheduledRunWorker struct {
	river.WorkerDefaults[ScheduledRunArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *ScheduledRunWorker) Timeout(*river.Job[ScheduledRunArgs]) time.Duration { return RunTimeout }

// Work implements river.Worker.
func (w *ScheduledRunWorker) Work(ctx context.Context, job *river.Job[ScheduledRunArgs]) error {
	run, err := w.svc.RunScheduled(ctx, job.Args.Scope(), job.Args.ScheduleID)
	switch {
	case errors.Is(err, errNotDue), errors.Is(err, ErrNotFound):
		return nil
	case err != nil:
		return jobs.Safe("scheduled agent run failed", err)
	}
	w.svc.logger.InfoContext(ctx, "agent: scheduled run", "schedule_id", job.Args.ScheduleID, "status", run.Status,
		"plans", run.Plans, "steps", run.Steps, "tokens", run.Tokens)
	return nil
}

// CallsPruneTickArgs is the daily fan-out of the call journal's retention: one CallsPruneArgs per
// member (the system path reads ids only; agent_calls is private to its owner).
type CallsPruneTickArgs struct{}

// Kind implements river.JobArgs.
func (CallsPruneTickArgs) Kind() string { return "agent.calls_prune_tick" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CallsPruneTickArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// CallsPruneArgs deletes one member's journaled agent calls past their retention.
type CallsPruneArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (CallsPruneArgs) Kind() string { return "agent.calls_prune" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CallsPruneArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// CallsPruneTickWorker fans the prune out to every member.
type CallsPruneTickWorker struct {
	river.WorkerDefaults[CallsPruneTickArgs]
	db  jobs.SystemDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *CallsPruneTickWorker) Timeout(*river.Job[CallsPruneTickArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *CallsPruneTickWorker) Work(ctx context.Context, _ *river.Job[CallsPruneTickArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "agent: daily call journal retention per member", `SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return CallsPruneArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// CallPruner deletes a member's calls past the journal's retention (actions.CallLog).
type CallPruner interface {
	Prune(ctx context.Context, s scope.Scope) (int, error)
}

// CallsPruneWorker runs CallsPruneArgs.
type CallsPruneWorker struct {
	river.WorkerDefaults[CallsPruneArgs]
	calls  CallPruner
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *CallsPruneWorker) Timeout(*river.Job[CallsPruneArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *CallsPruneWorker) Work(ctx context.Context, job *river.Job[CallsPruneArgs]) error {
	n, err := w.calls.Prune(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("agent: pruning the call journal failed", err)
	}
	if n > 0 {
		w.logger.InfoContext(ctx, "agent: call journal pruned", "deleted", n)
	}
	return nil
}

// callsPrunePeriodic runs the journal's retention every day (and on start).
func callsPrunePeriodic() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return CallsPruneTickArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

// schedulePeriodic ticks every minute.
func schedulePeriodic() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(time.Minute),
		func() (river.JobArgs, *river.InsertOpts) { return ScheduleTickArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
