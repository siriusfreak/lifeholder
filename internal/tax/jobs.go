package tax

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The nightly evaluation: one job per (open tax year, household member), each in that member's
// scope, so every member's findings (including the private ones) stay current and deadlines get
// announced even when nobody opens the Tax page.

// SystemDB is the part of db.DB the fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// EvaluateArgs evaluates one tax year in one member's scope. Ids only (§9.2).
type EvaluateArgs struct {
	jobs.ScopedArgs
	YearID uuid.UUID `json:"tax_year_id"`
	// Rules is the catalogue version the nightly fan-out queued it for: part of the unique args, so
	// the first run after a rules update is never swallowed by the hour's run of the old version.
	Rules string `json:"rules_version,omitempty"`
	// Rerun is the follow-up of a change made while an evaluation of the same args worked (it may
	// have read before the change): queueDebounced queues it instead of collapsing into the run.
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (EvaluateArgs) Kind() string { return "tax.evaluate" }

// InsertOpts implements river.JobArgsWithInsertOpts. Unique while unfinished only: an evaluation
// that already ran (this hour) never swallows a later change's (§9.88; before, a decision made
// within the hour of the last evaluation left list_tax_findings at the old figures until the
// night). The nightly fan-out is itself unique per hour and rules version.
func (EvaluateArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a EvaluateArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// Evaluator is the part of Service the worker needs.
type Evaluator interface {
	Evaluate(ctx context.Context, sc scope.Scope, year int, origin string) (EvalResult, error)
}

// EvaluateWorker runs EvaluateArgs.
type EvaluateWorker struct {
	river.WorkerDefaults[EvaluateArgs]
	db  DB
	svc Evaluator
}

// NewEvaluateWorker builds the worker.
func NewEvaluateWorker(db DB, svc Evaluator) *EvaluateWorker {
	return &EvaluateWorker{db: db, svc: svc}
}

// Timeout implements river.Worker: the sources are asked in-process, the rules are pure.
func (w *EvaluateWorker) Timeout(*river.Job[EvaluateArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *EvaluateWorker) Work(ctx context.Context, job *river.Job[EvaluateArgs]) error {
	var y Year
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		y, err = getYearByID(ctx, tx, job.Args.YearID)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		// Not visible to this member (a private year of the spouse) or gone: nothing to do.
		return nil
	}
	if err != nil {
		return err
	}
	// A closed year, or a year of a tax system this binary does not have (a newer release's, after a
	// rollback), is not evaluated: retrying could not change that.
	if y.Status != StatusOpen || unsupportedJurisdiction(y) != nil {
		return nil
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if _, err := w.svc.Evaluate(ctx, sc, y.Year, "system"); err != nil {
		return jobs.Safe("tax evaluation failed", err)
	}
	return nil
}

// EvaluateAllArgs is the periodic fan-out job. Rules is the catalogue version (unique args): two
// deploys within an hour each refresh findings when the rules changed between them; before, the
// second deploy's run-on-start was deduplicated by the first and the spouse's findings kept the old
// rules' figures until the next night.
type EvaluateAllArgs struct {
	Rules string `json:"rules_version,omitempty"`
}

// Kind implements river.JobArgs.
func (EvaluateAllArgs) Kind() string { return "tax.evaluate_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (EvaluateAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// EvaluateAllWorker enumerates (open year, member) pairs on the system path: tax_years ids and
// status plus users ids only, nothing else is readable there (§9.1).
type EvaluateAllWorker struct {
	river.WorkerDefaults[EvaluateAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewEvaluateAllWorker builds the worker.
func NewEvaluateAllWorker(db SystemDB, ins jobs.ManyInserter) *EvaluateAllWorker {
	return &EvaluateAllWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *EvaluateAllWorker) Work(ctx context.Context, job *river.Job[EvaluateAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: nightly evaluation per open year and member",
		fanOutOpenYearsSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return EvaluateArgs{ScopedArgs: jobs.Scoped(t.Scope), YearID: t.ID, Rules: job.Args.Rules}, nil
		})
	return err
}

// PeriodicEvaluateArgs are the fan-out's args: keyed by the running rules version.
func PeriodicEvaluateArgs() EvaluateAllArgs { return EvaluateAllArgs{Rules: RulesVersion} }

// PeriodicEvaluate runs the fan-out every night (and once at start, so a deploy refreshes findings).
func PeriodicEvaluate() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicEvaluateArgs(), nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// queueEvaluation records that the inputs of y changed (the caller's freshness row and, when it
// queues every member, the household-visible change row, §9.88) and
// queues the year's evaluation at once (delay > 0 debounces) for the caller and, with members and
// for the shared year, every other member: a person's decision on a shared row or setting changes
// the spouse's figures too (a source event or a register refresh stays the owner's, §6.2). A
// request arriving while an evaluation works queues its follow-up run (queueDebounced), so the
// change is read even when the running evaluation read before it. Years not open are not evaluated.
func queueEvaluation(ctx context.Context, ins JobClient, tx pgx.Tx, sc scope.Scope, y Year, delay time.Duration, now time.Time,
	members bool) error {
	if y.Status != StatusOpen {
		return nil
	}
	if err := markChanged(ctx, tx, sc, y.ID, now); err != nil {
		return err
	}
	shared := members && y.Visibility == scope.Household
	if shared {
		// The spouse's freshness row is private to her: the household-visible change row tells
		// her list_tax_findings that her queued evaluation has not run yet.
		if err := markSharedChange(ctx, tx, sc, y.ID, now); err != nil {
			return err
		}
	}
	if ins == nil {
		return nil
	}
	targets := []scope.Scope{sc}
	if shared {
		ms, err := listMembers(ctx, tx)
		if err != nil {
			return err
		}
		for _, m := range ms {
			if m.ID != sc.UserID {
				targets = append(targets, scope.Scope{UserID: m.ID, HouseholdID: sc.HouseholdID})
			}
		}
	}
	for _, t := range targets {
		if err := queueDebounced(ctx, ins, tx, EvaluateArgs{ScopedArgs: jobs.Scoped(t), YearID: y.ID}, delay, now); err != nil {
			return err
		}
	}
	return nil
}
