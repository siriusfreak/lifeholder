package emergency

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

// CheckArgs runs one member's check (Service.Check) in their scope. Ids only (§9.2).
type CheckArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (CheckArgs) Kind() string { return "emergency.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Checker is the part of Service the check worker needs.
type Checker interface {
	Check(ctx context.Context, sc scope.Scope) (CheckResult, error)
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
	res, err := w.svc.Check(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("emergency check failed", err)
	}
	w.logger.InfoContext(ctx, "emergency: checked", "updated", res.Refresh.Updated, "gone", res.Refresh.Gone,
		"warned", res.Warned, "released", res.Released, "review", res.Review)
	return nil
}

// NoticeArgs tells the other member (the job's scope) that Owner's binder opened or closed again.
type NoticeArgs struct {
	jobs.ScopedArgs
	Owner      uuid.UUID `json:"owner"`
	Event      string    `json:"event"` // released | relocked
	ReleasedAt time.Time `json:"released_at"`
}

// Kind implements river.JobArgs.
func (NoticeArgs) Kind() string { return "emergency.notice" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (NoticeArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5}
}

// Noticer is the part of Service the notice worker needs.
type Noticer interface {
	Notice(ctx context.Context, sc scope.Scope, owner uuid.UUID, event string, releasedAt time.Time) error
}

// NoticeWorker runs NoticeArgs.
type NoticeWorker struct {
	river.WorkerDefaults[NoticeArgs]
	svc Noticer
}

// Timeout implements river.Worker.
func (w *NoticeWorker) Timeout(*river.Job[NoticeArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *NoticeWorker) Work(ctx context.Context, job *river.Job[NoticeArgs]) error {
	a := job.Args
	if a.Event != noticeReleased && a.Event != noticeRelocked {
		return nil
	}
	if err := w.svc.Notice(ctx, a.Scope(), a.Owner, a.Event, a.ReleasedAt); err != nil {
		return jobs.Safe("emergency notice failed", err)
	}
	return nil
}

// PeriodicArgs is the hourly run: one CheckArgs per member. It also runs on start.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "emergency.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Minute}}
}

// PeriodicWorker fans out.
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "emergency: binder refresh, dead-man switch and review per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return CheckArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// hourly fires at a fixed minute of every hour: the dead-man switch is judged in days, so an hour
// late at most.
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
	return []*river.PeriodicJob{river.NewPeriodicJob(hourly{minute: 17},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}
