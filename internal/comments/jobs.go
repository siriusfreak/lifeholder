package comments

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// scopedFor is the scope of another member of the caller's household (the person asked).
func scopedFor(sc scope.Scope, user uuid.UUID) jobs.ScopedArgs {
	return jobs.ScopedArgs{UserID: user, HouseholdID: sc.HouseholdID}
}

var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// RequestTaskArgs makes the to-do of the person asked, in their scope. Ids only (§9.2).
type RequestTaskArgs struct {
	jobs.ScopedArgs
	RequestID uuid.UUID `json:"request_id"`
}

// Kind implements river.JobArgs.
func (RequestTaskArgs) Kind() string { return "comments.request_task" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RequestTaskArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// CloseTaskArgs closes the to-do of the person asked once the request is closed, in their scope.
type CloseTaskArgs struct {
	jobs.ScopedArgs
	RequestID uuid.UUID `json:"request_id"`
}

// Kind implements river.JobArgs.
func (CloseTaskArgs) Kind() string { return "comments.close_task" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CloseTaskArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// SweepArgs withdraws a member's open requests on records they made private again.
type SweepArgs struct{ jobs.ScopedArgs }

// Kind implements river.JobArgs.
func (SweepArgs) Kind() string { return "comments.sweep" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// PeriodicArgs is the daily sweep (and on start): one SweepArgs per member. A sweep touches at most
// sweepBatch requests and no LLM.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "comments.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// RequestTaskWorker runs RequestTaskArgs.
type RequestTaskWorker struct {
	river.WorkerDefaults[RequestTaskArgs]
	svc    *Service
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *RequestTaskWorker) Timeout(*river.Job[RequestTaskArgs]) time.Duration {
	return 30 * time.Second
}

// Work implements river.Worker.
func (w *RequestTaskWorker) Work(ctx context.Context, job *river.Job[RequestTaskArgs]) error {
	created, err := w.svc.CreateRequestTask(ctx, job.Args.Scope(), job.Args.RequestID)
	if err != nil {
		return jobs.Safe("comments: request to-do failed", err)
	}
	w.logger.InfoContext(ctx, "comments: request to-do", "created", created)
	return nil
}

// CloseTaskWorker runs CloseTaskArgs.
type CloseTaskWorker struct {
	river.WorkerDefaults[CloseTaskArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *CloseTaskWorker) Timeout(*river.Job[CloseTaskArgs]) time.Duration { return 30 * time.Second }

// Work implements river.Worker.
func (w *CloseTaskWorker) Work(ctx context.Context, job *river.Job[CloseTaskArgs]) error {
	if _, err := w.svc.CloseRequestTask(ctx, job.Args.Scope(), job.Args.RequestID); err != nil {
		return jobs.Safe("comments: closing a request to-do failed", err)
	}
	return nil
}

// SweepWorker runs SweepArgs.
type SweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	svc    *Service
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *SweepWorker) Timeout(*river.Job[SweepArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *SweepWorker) Work(ctx context.Context, job *river.Job[SweepArgs]) error {
	res, err := w.svc.Sweep(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("comments: sweep failed", err)
	}
	if res.Withdrawn > 0 || res.TodosClosed > 0 {
		w.logger.InfoContext(ctx, "comments: sweep", "withdrawn", res.Withdrawn, "todos_closed", res.TodosClosed)
	}
	return nil
}

// PeriodicWorker fans out the sweep to the members who asked anything (the system path reads ids
// only).
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "comments: daily sweep per member", `SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SweepArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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

func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 4, mins: 20},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// sharingChanged are the other modules' events that may make a record private again (their
// contracts; ids only cross): an account's sharing (its bookings follow), a document's, a contract's.
var sharingChanged = map[string]bool{
	"finance.account_updated": true,
	"document.updated":        true,
	"subscription.updated":    true,
}

// recordDeleted are the other modules' events that may have deleted a commented record (their
// contracts): an account with its bookings, a cash entry, a document; a contract's deletion comes as
// subscription.updated with change=deleted. The record's threads went with it (foreign key); every
// member gets a sweep so the to-do of the person asked closes.
var recordDeleted = map[string]bool{
	"finance.account_deleted": true,
	"finance.cash_updated":    true,
	"document.deleted":        true,
}

func deletesRecord(e events.Event) bool {
	if recordDeleted[e.Kind] {
		return true
	}
	if e.Kind != "subscription.updated" || len(e.Payload) == 0 {
		return false
	}
	var p struct {
		Change string `json:"change"`
	}
	return json.Unmarshal(e.Payload, &p) == nil && p.Change == "deleted"
}

// sweepDelay lets a burst of changes collapse into one sweep.
const sweepDelay = time.Minute

// EventHandler queues the event owner's sweep when a record's sharing may have changed: the
// restrictive policy hides the thread from the spouse at once, the sweep closes the to-do they were
// given.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "comments" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	deleted := deletesRecord(e)
	if (!sharingChanged[e.Kind] && !deleted) || h.ins == nil {
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := SweepArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(sweepDelay)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if deleted {
			// The deleted record's requests are gone for everyone: each member's sweep closes their
			// own to-dos (ids only; a sweep with nothing to do is one query).
			members, err := householdMembers(ctx, tx)
			if err != nil {
				return err
			}
			for _, m := range members {
				if _, err := h.ins.InsertTx(ctx, tx, SweepArgs{ScopedArgs: scopedFor(s, m.ID)}, &o); err != nil {
					return err
				}
			}
			return nil
		}
		// Only members with an open request that may need withdrawing get a sweep.
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM comment_requests WHERE status = 'open'`).Scan(&n); err != nil || n == 0 {
			return err
		}
		_, err := h.ins.InsertTx(ctx, tx, SweepArgs{ScopedArgs: jobs.Scoped(s)}, &o)
		return err
	})
}
