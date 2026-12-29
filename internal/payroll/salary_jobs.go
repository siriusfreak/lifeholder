package payroll

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// unfinished are the job states a new matching request collapses with (River needs available,
// pending, running and scheduled in a custom set); a request arriving while a run works queues the
// follow-up run (SalaryArgs.Rerun) so no booking is missed.
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// SalaryArgs runs one member's salary matching (Service.MatchSalaries) in their scope. Ids only.
type SalaryArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (SalaryArgs) Kind() string { return "payroll.match_salary" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SalaryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// salaryDebounce lets a bank sync's burst of imports collapse into one run.
const salaryDebounce = time.Minute

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// SalaryMatcher is the part of Service the worker needs.
type SalaryMatcher interface {
	MatchSalaries(ctx context.Context, sc scope.Scope) (SalaryRun, error)
	TidyNotices(ctx context.Context, sc scope.Scope) error
}

// SalaryWorker runs SalaryArgs.
type SalaryWorker struct {
	river.WorkerDefaults[SalaryArgs]
	svc    SalaryMatcher
	logger *slog.Logger
	// running serialises a member's run and its follow-up run.
	running sync.Map // uuid.UUID -> *sync.Mutex
}

// Timeout implements river.Worker.
func (w *SalaryWorker) Timeout(*river.Job[SalaryArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *SalaryWorker) Work(ctx context.Context, job *river.Job[SalaryArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	// The notices' upkeep rides on the daily per-member run (it runs on start too: the backfill).
	// A failed upkeep does not hold up the day's matching; the job fails after it (and retries both).
	tidyErr := w.svc.TidyNotices(ctx, job.Args.Scope())
	run, err := w.svc.MatchSalaries(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("salary matching failed", err)
	}
	w.logger.InfoContext(ctx, "payroll: salary matched", "payslips", run.Payslips, "matched", run.Matched,
		"problems", run.Problems, "extra", run.Extra, "changed", run.Changed)
	if tidyErr != nil {
		return jobs.Safe("payslip notices upkeep failed", tidyErr)
	}
	return nil
}

// SalaryPeriodicArgs is the daily run: one SalaryArgs per member. It also runs on start, which makes
// it the backfill over existing payslips and bookings, and it is what turns «pending» into «missing»
// once a month's payment window has closed.
type SalaryPeriodicArgs struct{}

// Kind implements river.JobArgs.
func (SalaryPeriodicArgs) Kind() string { return "payroll.match_salary_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SalaryPeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// SalaryPeriodicWorker fans out.
type SalaryPeriodicWorker struct {
	river.WorkerDefaults[SalaryPeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *SalaryPeriodicWorker) Timeout(*river.Job[SalaryPeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *SalaryPeriodicWorker) Work(ctx context.Context, _ *river.Job[SalaryPeriodicArgs]) error {
	// Members with a payslip only (ids only on the system path).
	_, err := jobs.FanOut(ctx, w.db, w.ins, "payroll: daily salary matching per member with payslips",
		`SELECT u.id, u.id, u.household_id FROM users u WHERE EXISTS (SELECT 1 FROM payslips p WHERE p.owner_id = u.id)`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SalaryArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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

func salaryPeriodic(loc *time.Location) *river.PeriodicJob {
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 40},
		func() (river.JobArgs, *river.InsertOpts) { return SalaryPeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

// Finance event kinds that change what the matcher sees (finance's contract; ids only cross).
const (
	financeTxImported     = "finance.transaction_imported"
	financeTxRenamed      = "finance.transaction_renamed"
	financeAccountUpdated = "finance.account_updated"
	financeAccountDeleted = "finance.account_deleted"
	financeTxCategorized  = "finance.transaction_categorized"
)

// salaryEvent says whether a finance event should re-run matching, and for whom: the event owner
// only, or every household member (a shared booking or account).
func salaryEvent(e eventInfo) (run, household bool) {
	switch e.Kind {
	case financeTxImported, financeTxRenamed:
		return true, e.Household
	case financeAccountUpdated, financeAccountDeleted:
		return true, true
	case financeTxCategorized:
		// A booking paired as a transfer between own accounts (or unpaired) is no longer a credit; one
		// the stories run categorised as a reimbursement (or no longer) is no longer (or again) pay.
		var p struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || (p.Source != "pair" && p.Source != "story") {
			return false, false
		}
		return true, e.Household
	}
	return false, false
}

type eventInfo struct {
	Kind      string
	Household bool
	Payload   json.RawMessage
}

// householdMembers lists a household's members for the fan-out (ids only).
const householdMembers = `SELECT id, id, household_id FROM users WHERE household_id = $1`

// queueSalaryForHousehold queues every member's run (system path: ids only, with a reason).
func queueSalaryForHousehold(ctx context.Context, db ModuleDB, ins Inserter, householdScope scope.Scope, at time.Time) error {
	return db.AsSystem(ctx, "payroll: salary matching for each member after a shared booking or account change", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, householdScope.HouseholdID)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (jobs.Target, error) {
			var t jobs.Target
			err := r.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID)
			return t, err
		})
		if err != nil {
			return err
		}
		for _, t := range targets {
			if err := queueSalaryMatch(ctx, ins, tx, t.Scope, &at); err != nil {
				return err
			}
		}
		return nil
	})
}
