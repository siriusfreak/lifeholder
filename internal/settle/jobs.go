package settle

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

// unfinished are the job states a new request collapses with; a request arriving while a run works
// queues the follow-up run (RunArgs.Rerun).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// RunArgs runs one member's settle-up (Service.Run) in their scope. Ids only (§9.2).
type RunArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
	// Now marks a run a person asked for («Проверить сейчас», a booking counted by hand): it does
	// not collapse into a debounced run scheduled for later.
	Now bool `json:"now,omitempty"`
}

// Kind implements river.JobArgs.
func (RunArgs) Kind() string { return "settle.run" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// runDebounce lets a bank sync's burst of imports collapse into one run; followDelay is how soon the
// other member's run follows a change of the household's rows.
const (
	runDebounce = 2 * time.Minute
	followDelay = 30 * time.Second
)

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// queueRun queues the member's run (opts nil: at once, never collapsing into a debounced one);
// when it collapsed into a run working right now, the follow-up run.
func queueRun(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	if ins == nil {
		return nil
	}
	now := opts == nil
	res, err := ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc), Now: now}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true, Now: now}, opts)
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
	running sync.Map // uuid.UUID -> *sync.Mutex: a member's run and its follow-up, one at a time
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
		return jobs.Safe("settle run failed", err)
	}
	w.logger.InfoContext(ctx, "settle: run", "contributions", res.Contributions, "entries", res.Entries,
		"changed", res.Changed, "task", res.Task)
	return nil
}

// PeriodicArgs is the daily run: one RunArgs per member (the month turns, the to-do follows). It
// also runs on start; each run reads only the member's bookings since the household's start month.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "settle.periodic" }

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
	_, err := jobs.FanOut(ctx, w.db, w.ins, "settle: daily run per member",
		`SELECT id, id, household_id FROM users`,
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

// After the morning bank syncs and the budget check.
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 50},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the run follows (their contracts; ids only cross).
var followed = map[string]bool{
	"finance.transaction_imported":    true, // new bookings
	"finance.transaction_categorized": true, // a category or a pair changed
	"finance.account_updated":         true, // sharing, name or IBAN of an account
	"finance.account_deleted":         true,
	"finance.cash_updated":            true, // cash entries are bookings
	"payroll.salary_checked":          true, // a payslip's net pay (split by income)
}

// EventHandler queues the event owner's run (debounced) when their bookings or pay change.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "settle" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if !followed[e.Kind] {
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := RunArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(runDebounce)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error { return queueRun(ctx, h.ins, tx, s, &o) })
}
