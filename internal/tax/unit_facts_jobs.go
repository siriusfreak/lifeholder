package tax

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The jobs of unit facts (unit_facts.go): each member's own refresh, queued when the member opts in
// and once a day for every member who shares a unit, so the aggregates follow the member's accounts.

// UnitFactsArgs refreshes one member's shared aggregates (Service.RefreshUnitFacts) in their scope.
// Ids only (§9.2).
type UnitFactsArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (UnitFactsArgs) Kind() string { return "tax.unit_facts" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (UnitFactsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

func (a UnitFactsArgs) rerun() river.JobArgs { a.Rerun = true; return a }

// UnitFactsRefresher is the part of Service the worker needs.
type UnitFactsRefresher interface {
	RefreshUnitFacts(ctx context.Context, sc scope.Scope) (UnitFactsRun, error)
}

// UnitFactsWorker runs UnitFactsArgs.
type UnitFactsWorker struct {
	river.WorkerDefaults[UnitFactsArgs]
	svc    UnitFactsRefresher
	logger *slog.Logger
}

// NewUnitFactsWorker builds the worker.
func NewUnitFactsWorker(svc UnitFactsRefresher, logger *slog.Logger) *UnitFactsWorker {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &UnitFactsWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker: the providers are asked in-process.
func (w *UnitFactsWorker) Timeout(*river.Job[UnitFactsArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *UnitFactsWorker) Work(ctx context.Context, _ *river.Job[UnitFactsArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	run, err := w.svc.RefreshUnitFacts(ctx, sc)
	if err != nil {
		return jobs.Safe("tax unit facts failed", err)
	}
	if run.Written+run.Removed > 0 {
		w.logger.InfoContext(ctx, "tax: unit facts", "written", run.Written, "removed", run.Removed, "kept", run.Kept,
			"skipped", run.Skipped)
	}
	return nil
}

// UnitFactsAllArgs is the daily fan-out: one UnitFactsArgs per member who shares a unit.
type UnitFactsAllArgs struct{}

// Kind implements river.JobArgs.
func (UnitFactsAllArgs) Kind() string { return "tax.unit_facts_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (UnitFactsAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// UnitFactsAllWorker fans out over the members who share (ids only on the system path).
type UnitFactsAllWorker struct {
	river.WorkerDefaults[UnitFactsAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewUnitFactsAllWorker builds the worker.
func NewUnitFactsAllWorker(db SystemDB, ins jobs.ManyInserter) *UnitFactsAllWorker {
	return &UnitFactsAllWorker{db: db, ins: ins}
}

// Timeout implements river.Worker.
func (w *UnitFactsAllWorker) Timeout(*river.Job[UnitFactsAllArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *UnitFactsAllWorker) Work(ctx context.Context, _ *river.Job[UnitFactsAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: unit facts per member who shares",
		unitFactsFanOutSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return UnitFactsArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicUnitFacts runs the fan-out once a day, and on start.
func PeriodicUnitFacts() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return UnitFactsAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// unitFactsJobs registers the member's refresh and the daily fan-out.
func (m *Module) unitFactsJobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewUnitFactsWorker(m.svc, m.logger)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewUnitFactsAllWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicUnitFacts())
	return nil
}
