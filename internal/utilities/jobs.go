package utilities

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// unfinished are the job states a new request collapses with.
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// RunArgs runs one member's run (Service.Run) in their scope. Ids only (§9.2).
type RunArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (RunArgs) Kind() string { return "utilities.run" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// runDebounce lets a bank sync's burst of imports collapse into one run.
const runDebounce = 3 * time.Minute

// queueRun queues the member's run (opts nil: at once); when it collapsed into a run working right now,
// the follow-up run.
func queueRun(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || res == nil || !res.UniqueSkippedAsDuplicate || res.Job == nil || res.Job.State != rivertype.JobStateRunning {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

// Runner is the part of Service the worker needs.
type Runner interface {
	Run(ctx context.Context, sc scope.Scope) (RunResult, error)
}

// RunWorker runs RunArgs.
type RunWorker struct {
	river.WorkerDefaults[RunArgs]
	svc     Runner
	logger  *slog.Logger
	running sync.Map // uuid.UUID -> *sync.Mutex
}

// Timeout implements river.Worker.
func (w *RunWorker) Timeout(*river.Job[RunArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *RunWorker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	res, err := w.svc.Run(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("utilities run failed", err)
	}
	w.logger.InfoContext(ctx, "utilities: run", "contracts", res.Contracts, "payments", res.Payments,
		"ambiguous", res.Ambiguous, "tasks", res.Tasks)
	return nil
}

// PeriodicArgs is the daily run, also on start: one RunArgs per member of a household that has a
// utility contract (a household without one costs nothing).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "utilities.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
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
	_, err := jobs.FanOut(ctx, w.db, w.ins, "utilities: daily run per member with contracts",
		`SELECT u.id, u.id, u.household_id FROM users u
		 WHERE EXISTS (SELECT 1 FROM utility_contracts c WHERE c.household_id = u.household_id)`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return RunArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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

// After the morning bank syncs: the projection moves with the calendar even without new bookings.
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 50},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true}),
		// The one-time letters backfill: on start (and daily, a no-op once every member's ran).
		river.NewPeriodicJob(dailyAt{loc: loc, hour: 3, mins: 20},
			func() (river.JobArgs, *river.InsertOpts) { return LettersStartArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the run follows (their contracts; ids only cross). The documents' events
// (document.extracted, document.updated, document.deleted) queue the energy-letter pass (letter_jobs.go).
var followed = map[string]bool{
	"finance.transaction_imported":    true,
	"finance.transaction_categorized": true,
	"finance.account_updated":         true,
	"finance.account_deleted":         true,
}

// EventHandler queues the event owner's run (debounced) when their bookings change and their household
// has a utility contract.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
	// lettersReady: the energy-letter pass is available; publisher republishes after a document's deletion.
	lettersReady bool
	publisher    events.Publisher
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "utilities" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch {
	case letterEvents[e.Kind]:
		return h.queueLetter(ctx, e)
	case e.Kind == "document.deleted":
		return h.letterDeleted(ctx, e)
	case !followed[e.Kind]:
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := RunArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(runDebounce)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM utility_contracts)`).Scan(&any); err != nil || !any {
			return err
		}
		return queueRun(ctx, h.ins, tx, s, &o)
	})
}
