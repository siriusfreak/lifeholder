package fees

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

// RunArgs runs one member's audit (Service.Audit) in their scope. Ids only (§9.2).
type RunArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (RunArgs) Kind() string { return "fees.audit" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RunArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// runDebounce lets a bank sync's burst of imports collapse into one run.
const runDebounce = 3 * time.Minute

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// queueRun queues the member's run (opts nil: at once); when it collapsed into a run working right
// now, the follow-up run.
func queueRun(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, RunArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

// Auditor is the part of Service the worker needs.
type Auditor interface {
	Audit(ctx context.Context, sc scope.Scope) (RunResult, error)
}

// RunWorker runs RunArgs.
type RunWorker struct {
	river.WorkerDefaults[RunArgs]
	svc     Auditor
	logger  *slog.Logger
	running sync.Map // uuid.UUID -> *sync.Mutex: a member's run and its follow-up, one at a time
}

// Timeout implements river.Worker (the ECB rates are fetched once per currency).
func (w *RunWorker) Timeout(*river.Job[RunArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *RunWorker) Work(ctx context.Context, job *river.Job[RunArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	res, err := w.svc.Audit(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("fee audit failed", err)
	}
	w.logger.InfoContext(ctx, "fees: audited", "items", res.Items, "changed", res.Changed, "removed", res.Removed,
		"hints", res.Hints, "tasks", res.Tasks, "fx_checked", res.FXChecked, "fx_no_rate", res.FXNoRate)
	return nil
}

// PeriodicArgs is the daily run: one RunArgs per member. It also runs on start (the backfill).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "fees.periodic" }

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
	_, err := jobs.FanOut(ctx, w.db, w.ins, "fees: daily audit per member",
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

// The daily run comes after the morning bank syncs, the subscriptions detection and the dunning
// check (08:10): the 12-month window moves with the calendar even without new bookings.
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 40},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the run follows (their contracts; ids only cross).
var followed = map[string]bool{
	"finance.transaction_imported":    true, // new bookings
	"finance.transaction_categorized": true, // a booking (re)categorised as a fee, or paired as a transfer
	"finance.account_updated":         true, // kind, name or sharing of an account
	"finance.account_deleted":         true,
	"invest.events_imported":          true, // broker fees
	"subscription.updated":            true, // cadence, status, sharing
	"subscription.price_changed":      true,
	"dunning.updated":                 true, // a letter's fees or payment
}

// EventHandler queues the event owner's run (debounced) when their bookings, broker events,
// subscriptions or letters change.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "fees" }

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
