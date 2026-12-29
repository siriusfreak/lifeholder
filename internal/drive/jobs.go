package drive

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SyncArgs syncs one person's watched folder, in their scope. Ids only (§9.2).
type SyncArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (SyncArgs) Kind() string { return "drive.sync" }

// InsertOpts implements river.JobArgsWithInsertOpts: unique per person while one is queued or
// running, so a periodic tick and a click on "sync now" never read the feed twice at once.
func (SyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLiveGoogle, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// Syncer is the part of Service the worker needs.
type Syncer interface {
	Sync(ctx context.Context, sc scope.Scope) (SyncResult, error)
}

// SyncWorker runs SyncArgs.
type SyncWorker struct {
	river.WorkerDefaults[SyncArgs]
	svc Syncer
}

// NewSyncWorker builds the worker.
func NewSyncWorker(svc Syncer) *SyncWorker { return &SyncWorker{svc: svc} }

// Timeout implements river.Worker: up to maxDownloadsPerRun files of up to 50 MB.
func (w *SyncWorker) Timeout(*river.Job[SyncArgs]) time.Duration { return 10 * time.Minute }

// Work implements river.Worker.
func (w *SyncWorker) Work(ctx context.Context, _ *river.Job[SyncArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	_, err = w.svc.Sync(ctx, sc)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotConfigured):
		return river.JobCancel(jobs.Safe("drive watch not configured", err))
	}
	if snooze := jobs.SnoozeOnRateLimit(err, 15*time.Minute); snooze != err {
		return snooze
	}
	return jobs.Safe("drive sync failed", err)
}

// PollArgs is the periodic job: one SyncArgs per enabled watch.
type PollArgs struct{}

// Kind implements river.JobArgs.
func (PollArgs) Kind() string { return "drive.poll" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PollArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// SystemDB is the part of db.DB the fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// PollWorker enumerates enabled watches on the system path (ids and the enabled flag only) and
// queues a sync in each owner's scope.
type PollWorker struct {
	river.WorkerDefaults[PollArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewPollWorker builds the worker.
func NewPollWorker(db SystemDB, ins jobs.ManyInserter) *PollWorker {
	return &PollWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *PollWorker) Work(ctx context.Context, _ *river.Job[PollArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "drive: poll fan-out per enabled watch",
		`SELECT id, owner_id, household_id FROM drive_watches WHERE enabled`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SyncArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicPoll is the periodic job definition.
func PeriodicPoll(every time.Duration) *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(every),
		func() (river.JobArgs, *river.InsertOpts) { return PollArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
