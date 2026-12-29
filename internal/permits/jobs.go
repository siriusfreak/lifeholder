package permits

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

// unfinished are the job states a new request collapses with (River needs available, pending,
// running and scheduled in a custom set); a request arriving while a run works queues the follow-up
// run (CheckArgs.Rerun).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// CheckArgs runs one person's check (Service.Check) in their scope. Ids only (§9.2).
type CheckArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
	// Now marks a run asked for at once (a person's change, «Проверить сейчас»): it is unique apart
	// from the debounced runs events schedule, so it never waits a minute behind one of them.
	Now bool `json:"now,omitempty"`
}

// Kind implements river.JobArgs.
func (CheckArgs) Kind() string { return "permits.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// checkDebounce lets an upload's or a calendar sync's burst of events collapse into one run.
const checkDebounce = time.Minute

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// queueCheck queues the person's run (opts nil: at once); when it collapsed into a run working right
// now, the follow-up run.
func queueCheck(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	now := opts == nil
	res, err := ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc), Now: now}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true, Now: now}, opts)
	return err
}

// Checker is the part of Service the worker needs.
type Checker interface {
	Check(ctx context.Context, sc scope.Scope) (CheckResult, error)
}

// CheckWorker runs CheckArgs.
type CheckWorker struct {
	river.WorkerDefaults[CheckArgs]
	svc     Checker
	logger  *slog.Logger
	running sync.Map // uuid.UUID -> *sync.Mutex: a person's run and its follow-up run, one at a time
}

// Timeout implements river.Worker.
func (w *CheckWorker) Timeout(*river.Job[CheckArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *CheckWorker) Work(ctx context.Context, job *river.Job[CheckArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	res, err := w.svc.Check(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("permits check failed", err)
	}
	w.logger.InfoContext(ctx, "permits: checked", "proposed", res.Proposed, "trips_proposed", res.TripsProposed,
		"trips_dropped", res.TripsDropped, "tasks", res.Tasks, "closed", res.Closed)
	return nil
}

// PeriodicArgs is the daily run: one CheckArgs per member. It also runs on start (the backfill).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "permits.periodic" }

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
	_, err := jobs.FanOut(ctx, w.db, w.ins, "permits: daily documents and permits check per member",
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

func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 55},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the check follows (their contracts; ids only cross). Each concerns the
// event owner's own data: their payslip, their calendar, their document.
const (
	payrollPayslipImported = "payroll.payslip_imported"
	calendarSynced         = "calendar.synced"
	documentExtracted      = "document.extracted"
)

// EventHandler queues the owner's check when their payslips, calendar or documents change.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "permits" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case payrollPayslipImported, calendarSynced, documentExtracted:
	default:
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := CheckArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(checkDebounce)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error { return queueCheck(ctx, h.ins, tx, s, &o) })
}
