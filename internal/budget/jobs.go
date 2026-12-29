package budget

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
// queues the follow-up run (CheckArgs.Rerun).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// CheckArgs runs one member's check (Service.Check) in their scope. Ids only (§9.2).
type CheckArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (CheckArgs) Kind() string { return "budget.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// checkDebounce lets a bank sync's burst of events collapse into one run.
const checkDebounce = time.Minute

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// queueCheck queues the member's run (opts nil: at once); when it collapsed into a run working right
// now, the follow-up run.
func queueCheck(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	if ins == nil {
		return nil
	}
	res, err := ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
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
	running sync.Map // uuid.UUID -> *sync.Mutex: a member's run and its follow-up, one at a time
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
		return jobs.Safe("budget check failed", err)
	}
	w.logger.InfoContext(ctx, "budget: checked", "learned", res.Learned, "opened", res.AlertsOpened,
		"closed", res.AlertsClosed, "share_changed", res.ShareChanged)
	return nil
}

// PeriodicArgs is the daily run: one CheckArgs per member. It also runs on start (the backfill).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "budget.periodic" }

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
	_, err := jobs.FanOut(ctx, w.db, w.ins, "budget: daily budget check per member",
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
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 45},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the check follows (their contracts; ids only cross).
const (
	financeTxImported    = "finance.transaction_imported"
	financeTxCategorized = "finance.transaction_categorized"
	financeAccountUpdate = "finance.account_updated"
	payrollSalaryChecked = "payroll.salary_checked"
)

// EventHandler queues the checks a booking or salary change concerns: the event owner's, and for
// a household event every member's (a shared booking counts in the other member's household
// envelopes too).
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "budget" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case financeTxImported, financeTxCategorized, financeAccountUpdate, payrollSalaryChecked:
	default:
		return nil
	}
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := CheckArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(checkDebounce)
	return h.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		members := []scope.Scope{owner}
		if e.Visibility == scope.Household {
			ids, err := householdMembers(ctx, tx)
			if err != nil {
				return err
			}
			members = members[:0]
			for _, id := range ids {
				members = append(members, scope.Scope{UserID: id, HouseholdID: e.HouseholdID})
			}
		}
		for _, m := range members {
			opts := o
			if err := queueCheck(ctx, h.ins, tx, m, &opts); err != nil {
				return err
			}
		}
		return nil
	})
}
