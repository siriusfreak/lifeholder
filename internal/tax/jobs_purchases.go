package tax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Jobs of the purchase register (spec §6.1). Args carry ids, years and flags only (§9.2).

// unfinished are the states a new request collapses with (River requires available, pending,
// running and scheduled in a custom set). A request arriving while a run works queues the
// follow-up run (Rerun) instead, so input that arrives mid-run is never lost.
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// refreshDebounce lets a bank sync's or a mail backfill's burst of events collapse into one run.
const refreshDebounce = 2 * time.Minute

// PurchasesRefreshArgs rebuilds one owner's register for one year.
type PurchasesRefreshArgs struct {
	jobs.ScopedArgs
	Year  int  `json:"year"`
	Bulk  bool `json:"bulk,omitempty"`
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (PurchasesRefreshArgs) Kind() string { return "tax.purchases_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// queueRefresh queues the owner's purchase and insurance register refreshes for year; delay > 0
// debounces them. A request that collapsed into a running job queues the follow-up run.
func queueRefresh(ctx context.Context, ins JobClient, tx pgx.Tx, sc scope.Scope, year int, delay time.Duration, now time.Time) error {
	if ins == nil {
		return nil
	}
	if err := queueDebounced(ctx, ins, tx, PurchasesRefreshArgs{ScopedArgs: jobs.Scoped(sc), Year: year}, delay, now); err != nil {
		return err
	}
	if err := queueDebounced(ctx, ins, tx, InsurancesRefreshArgs{ScopedArgs: jobs.Scoped(sc), Year: year}, delay, now); err != nil {
		return err
	}
	if err := queueDebounced(ctx, ins, tx, TripsRefreshArgs{ScopedArgs: jobs.Scoped(sc), Year: year}, delay, now); err != nil {
		return err
	}
	if _, ok := UnterhaltParamsFor(year); !ok {
		return nil
	}
	return queueDebounced(ctx, ins, tx, UnterhaltRefreshArgs{ScopedArgs: jobs.Scoped(sc), Year: year}, delay, now)
}

// rerunnable is a refresh job that can ask for a follow-up run.
type rerunnable interface {
	river.JobArgs
	InsertOpts() river.InsertOpts
	rerun() river.JobArgs
}

func (a PurchasesRefreshArgs) rerun() river.JobArgs  { a.Rerun = true; return a }
func (a InsurancesRefreshArgs) rerun() river.JobArgs { a.Rerun = true; return a }

func queueDebounced(ctx context.Context, ins JobClient, tx pgx.Tx, args rerunnable, delay time.Duration, now time.Time) error {
	opts := args.InsertOpts()
	if delay > 0 {
		opts.ScheduledAt = now.Add(delay)
	}
	res, err := ins.InsertTx(ctx, tx, args, &opts)
	if err != nil || res == nil || !res.UniqueSkippedAsDuplicate || res.Job == nil || !mayHaveRead(res.Job, now) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, args.rerun(), &opts)
	return err
}

// rerunMargin: a job due within it may be fetched before the caller's transaction commits.
const rerunMargin = 5 * time.Second

// mayHaveRead reports whether the unfinished job a change collapsed into may read its data before
// the change commits: it runs, or it is due (available, or scheduled/retryable within the margin)
// and a worker can fetch it before this transaction commits. Such a change queues a follow-up run
// (unique too, so at most one waits); a job due later reads the change itself.
func mayHaveRead(j *rivertype.JobRow, now time.Time) bool {
	switch j.State {
	case rivertype.JobStateRunning, rivertype.JobStateAvailable, rivertype.JobStatePending:
		return true
	case rivertype.JobStateScheduled, rivertype.JobStateRetryable:
		return !j.ScheduledAt.After(now.Add(rerunMargin))
	}
	return false
}

// InsurancesRefreshArgs rebuilds one owner's insurance register for one year.
type InsurancesRefreshArgs struct {
	jobs.ScopedArgs
	Year  int  `json:"year"`
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (InsurancesRefreshArgs) Kind() string { return "tax.insurances_refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (InsurancesRefreshArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// InsuranceRefresher is the part of Service the insurance refresh worker needs.
type InsuranceRefresher interface {
	RefreshInsurances(ctx context.Context, sc scope.Scope, year int) (InsuranceRefreshStats, error)
}

// InsurancesRefreshWorker runs InsurancesRefreshArgs (the refresh takes a per-owner advisory lock).
type InsurancesRefreshWorker struct {
	river.WorkerDefaults[InsurancesRefreshArgs]
	svc    InsuranceRefresher
	logger *slog.Logger
}

// NewInsurancesRefreshWorker builds the worker.
func NewInsurancesRefreshWorker(svc InsuranceRefresher, logger *slog.Logger) *InsurancesRefreshWorker {
	return &InsurancesRefreshWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker.
func (w *InsurancesRefreshWorker) Timeout(*river.Job[InsurancesRefreshArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *InsurancesRefreshWorker) Work(ctx context.Context, job *river.Job[InsurancesRefreshArgs]) error {
	st, err := w.svc.RefreshInsurances(ctx, job.Args.Scope(), job.Args.Year)
	if errors.Is(err, ErrUnsupported) {
		return nil
	}
	if err != nil {
		return jobs.SnoozeOnRateLimit(jobs.Safe("tax: insurance register refresh failed", err), time.Minute)
	}
	w.logger.InfoContext(ctx, "tax: insurance register refreshed", "year", job.Args.Year, "created", st.Created,
		"updated", st.Updated, "bookings", st.Bookings, "rekeyed", st.Rekeyed)
	return nil
}

// PurchaseRefresher is the part of Service the refresh worker needs.
type PurchaseRefresher interface {
	RefreshPurchases(ctx context.Context, sc scope.Scope, year int, bulk bool) (RefreshStats, error)
}

// PurchasesRefreshWorker runs PurchasesRefreshArgs. The advisory lock in the refresh serialises an
// owner's year runs (their windows overlap); the mutex keeps a run and its follow-up apart.
type PurchasesRefreshWorker struct {
	river.WorkerDefaults[PurchasesRefreshArgs]
	svc     PurchaseRefresher
	logger  *slog.Logger
	running sync.Map
}

// NewPurchasesRefreshWorker builds the worker.
func NewPurchasesRefreshWorker(svc PurchaseRefresher, logger *slog.Logger) *PurchasesRefreshWorker {
	return &PurchasesRefreshWorker{svc: svc, logger: logger}
}

// Timeout implements river.Worker.
func (w *PurchasesRefreshWorker) Timeout(*river.Job[PurchasesRefreshArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *PurchasesRefreshWorker) Work(ctx context.Context, job *river.Job[PurchasesRefreshArgs]) error {
	key := fmt.Sprintf("%s/%d", job.Args.UserID, job.Args.Year)
	mu, _ := w.running.LoadOrStore(key, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	st, err := w.svc.RefreshPurchases(ctx, job.Args.Scope(), job.Args.Year, job.Args.Bulk)
	if errors.Is(err, ErrUnsupported) {
		return nil
	}
	if err != nil {
		return jobs.Safe("tax: purchase register refresh failed", err)
	}
	w.logger.InfoContext(ctx, "tax: purchase register refreshed", "year", job.Args.Year, "created", st.Created,
		"updated", st.Updated, "unchanged", st.Unchanged, "merged", st.Merged, "deleted", st.Deleted,
		"orphaned", st.Orphaned, "reclassified", st.Reclassified, "unclassified", st.Unclassified)
	return nil
}

// PurchasesClassifyArgs runs the LLM layer over one owner's waiting lines.
type PurchasesClassifyArgs struct {
	jobs.ScopedArgs
	Bulk bool `json:"bulk,omitempty"`
}

// Kind implements river.JobArgs.
func (PurchasesClassifyArgs) Kind() string { return "tax.purchases_classify" }

// InsertOpts implements river.JobArgsWithInsertOpts: incremental runs on llm_live (priority 3),
// the backfill's on llm_bulk (priority 4).
func (a PurchasesClassifyArgs) InsertOpts() river.InsertOpts {
	o := river.InsertOpts{Queue: jobs.QueueLLMLive, Priority: 3, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
	if a.Bulk {
		o.Queue, o.Priority = jobs.QueueLLMBulk, 4
	}
	return o
}

func (a PurchasesClassifyArgs) opts() *river.InsertOpts {
	o := a.InsertOpts()
	return &o
}

// PurchaseClassifier is the part of Service the classify worker needs.
type PurchaseClassifier interface {
	ClassifyPurchases(ctx context.Context, sc scope.Scope, bulk bool) (ClassifyResult, error)
}

// PurchasesClassifyWorker runs PurchasesClassifyArgs; it loops (by snoozing) until no line waits,
// snoozes an hour on the daily budget and to the next day on the owner's cap.
type PurchasesClassifyWorker struct {
	river.WorkerDefaults[PurchasesClassifyArgs]
	svc    PurchaseClassifier
	now    func() time.Time
	logger *slog.Logger
}

// NewPurchasesClassifyWorker builds the worker.
func NewPurchasesClassifyWorker(svc PurchaseClassifier, now func() time.Time, logger *slog.Logger) *PurchasesClassifyWorker {
	return &PurchasesClassifyWorker{svc: svc, now: now, logger: logger}
}

// Timeout implements river.Worker.
func (w *PurchasesClassifyWorker) Timeout(*river.Job[PurchasesClassifyArgs]) time.Duration {
	return 10 * time.Minute
}

// Work implements river.Worker.
func (w *PurchasesClassifyWorker) Work(ctx context.Context, job *river.Job[PurchasesClassifyArgs]) error {
	res, err := w.svc.ClassifyPurchases(ctx, job.Args.Scope(), job.Args.Bulk)
	switch {
	case errors.Is(err, llm.ErrBudgetExceeded):
		return river.JobSnooze(time.Hour)
	case errors.Is(err, ErrDailyCap):
		now := w.now()
		return river.JobSnooze(startOfDay(now).AddDate(0, 0, 1).Sub(now) + time.Minute)
	case err != nil:
		return jobs.SnoozeOnRateLimit(jobs.Safe("tax: purchase classification failed", err), time.Minute)
	}
	w.logger.InfoContext(ctx, "tax: purchase lines classified", "classified", res.Classified, "cached", res.Cached,
		"failed", res.Failed, "remaining", res.Remaining, "calls", res.Calls)
	if res.Remaining > 0 && res.Classified+res.Cached+res.Failed > 0 {
		return river.JobSnooze(5 * time.Second)
	}
	return nil
}

// PurchasesBackfillArgs runs the confirmed backfill: refresh each year, then classify in bulk.
type PurchasesBackfillArgs struct {
	jobs.ScopedArgs
	Years     []int `json:"years"`
	Confirmed bool  `json:"confirmed"`
}

// Kind implements river.JobArgs.
func (PurchasesBackfillArgs) Kind() string { return "tax.purchases_backfill" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesBackfillArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMBulk, Priority: 4, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// PurchaseBackfiller is the part of Service the backfill worker needs.
type PurchaseBackfiller interface {
	RunPurchaseBackfill(ctx context.Context, sc scope.Scope, years []int) error
}

// PurchasesBackfillWorker runs PurchasesBackfillArgs.
type PurchasesBackfillWorker struct {
	river.WorkerDefaults[PurchasesBackfillArgs]
	svc PurchaseBackfiller
}

// NewPurchasesBackfillWorker builds the worker.
func NewPurchasesBackfillWorker(svc PurchaseBackfiller) *PurchasesBackfillWorker {
	return &PurchasesBackfillWorker{svc: svc}
}

// Timeout implements river.Worker.
func (w *PurchasesBackfillWorker) Timeout(*river.Job[PurchasesBackfillArgs]) time.Duration {
	return 15 * time.Minute
}

// Work implements river.Worker.
func (w *PurchasesBackfillWorker) Work(ctx context.Context, job *river.Job[PurchasesBackfillArgs]) error {
	if !job.Args.Confirmed {
		return river.JobCancel(errors.New("tax: backfill without confirmation"))
	}
	if err := w.svc.RunPurchaseBackfill(ctx, job.Args.Scope(), job.Args.Years); err != nil {
		return jobs.Safe("tax: purchase backfill failed", err)
	}
	return nil
}

// PurchasesNightlyArgs is the nightly safety net (missed events, links removed directly): one
// PurchasesMemberArgs per member.
type PurchasesNightlyArgs struct{}

// Kind implements river.JobArgs.
func (PurchasesNightlyArgs) Kind() string { return "tax.purchases_nightly" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesNightlyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PurchasesNightlyWorker fans out over the members on the system path (ids only, §9.1).
type PurchasesNightlyWorker struct {
	river.WorkerDefaults[PurchasesNightlyArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewPurchasesNightlyWorker builds the worker.
func NewPurchasesNightlyWorker(db SystemDB, ins jobs.ManyInserter) *PurchasesNightlyWorker {
	return &PurchasesNightlyWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *PurchasesNightlyWorker) Work(ctx context.Context, _ *river.Job[PurchasesNightlyArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tax: nightly purchase register refresh per member",
		fanOutMembersSQL,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return PurchasesMemberArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PurchasesMemberArgs queues one member's refresh for each open year in range.
type PurchasesMemberArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (PurchasesMemberArgs) Kind() string { return "tax.purchases_member" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasesMemberArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PurchasesMemberWorker runs PurchasesMemberArgs.
type PurchasesMemberWorker struct {
	river.WorkerDefaults[PurchasesMemberArgs]
	db  DB
	ins JobClient
	now func() time.Time
}

// NewPurchasesMemberWorker builds the worker.
func NewPurchasesMemberWorker(db DB, ins JobClient, now func() time.Time) *PurchasesMemberWorker {
	return &PurchasesMemberWorker{db: db, ins: ins, now: now}
}

// Work implements river.Worker.
func (w *PurchasesMemberWorker) Work(ctx context.Context, job *river.Job[PurchasesMemberArgs]) error {
	sc := job.Args.Scope()
	return w.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		years, err := refreshYears(ctx, tx, w.now())
		if err != nil {
			return err
		}
		for _, y := range years {
			if err := queueRefresh(ctx, w.ins, tx, sc, y, 0, w.now()); err != nil {
				return err
			}
		}
		return nil
	})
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

// PeriodicPurchases runs the nightly refresh at 03:30 in the household's zone (not on start: a
// deploy does not rebuild every register). The refresh is deterministic; the LLM layer waits for
// the owner's confirmed backfill estimate.
func PeriodicPurchases(loc *time.Location) *river.PeriodicJob {
	if loc == nil {
		loc = time.UTC
	}
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 3, mins: 30},
		func() (river.JobArgs, *river.InsertOpts) { return PurchasesNightlyArgs{}, nil }, nil)
}
