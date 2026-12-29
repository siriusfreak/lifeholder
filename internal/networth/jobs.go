package networth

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

// SnapshotArgs runs one member's snapshot (Service.Snapshot) in their scope. Ids only (§9.2).
type SnapshotArgs struct {
	jobs.ScopedArgs
	// Full recomputes every month since the history start (a setting changed).
	Full  bool `json:"full,omitempty"`
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (SnapshotArgs) Kind() string { return "networth.snapshot" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SnapshotArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// queueSnapshot queues a member's run; when it collapsed into a run working right now, the
// follow-up run.
func queueSnapshot(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, full bool, opts *river.InsertOpts) error {
	args := SnapshotArgs{ScopedArgs: jobs.Scoped(sc), Full: full}
	res, err := ins.InsertTx(ctx, tx, args, opts)
	if err != nil || res == nil || !res.UniqueSkippedAsDuplicate || res.Job == nil || res.Job.State != rivertype.JobStateRunning {
		return err
	}
	args.Rerun = true
	_, err = ins.InsertTx(ctx, tx, args, opts)
	return err
}

// Snapshotter is the part of Service the worker needs.
type Snapshotter interface {
	Snapshot(ctx context.Context, sc scope.Scope, full bool) (SnapshotRun, error)
}

// SnapshotWorker runs SnapshotArgs.
type SnapshotWorker struct {
	river.WorkerDefaults[SnapshotArgs]
	svc     Snapshotter
	logger  *slog.Logger
	running sync.Map // member id -> *sync.Mutex
}

// Timeout implements river.Worker.
func (w *SnapshotWorker) Timeout(*river.Job[SnapshotArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *SnapshotWorker) Work(ctx context.Context, job *river.Job[SnapshotArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	run, err := w.svc.Snapshot(ctx, job.Args.Scope(), job.Args.Full)
	if err != nil {
		return jobs.Safe("networth snapshot failed", err)
	}
	w.logger.InfoContext(ctx, "networth: snapshot", "months", run.Months, "tasks", run.Tasks, "full", job.Args.Full)
	return nil
}

// PeriodicArgs is the daily run: one SnapshotArgs per member. It also runs on start (the backfill).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "networth.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PeriodicWorker fans out over the members (ids only on the system path).
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "networth: daily snapshot per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SnapshotArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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

// periodicJobs: after the morning bank syncs (08:10).
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 10},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules after which past months must be recomputed (their contracts; ids
// only cross): an account appeared, went or changed visibility; the history start moved; a broker
// account's history changed (an import or sync added events — often of past months —, a transfer
// was linked to another account or inferred, an account was created or re-shared).
const (
	financeAccountCreated = "finance.account_created"
	financeAccountUpdated = "finance.account_updated"
	financeAccountDeleted = "finance.account_deleted"
	householdUpdated      = "identity.household_updated"
	investEventsImported  = "invest.events_imported"
	investTransferUpdated = "invest.transfer_updated"
	investAccountUpdated  = "invest.account_updated"
	// originIngest is finance's event origin for a bank sync.
	originIngest = "ingest"
)

// rebuildDebounce lets a burst of account events collapse into one run.
const rebuildDebounce = 2 * time.Minute

// EventHandler queues full rebuilds: the event owner's for a private event, every member's for a
// household one (a joint account counts for both).
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "networth" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case financeAccountCreated, financeAccountUpdated, financeAccountDeleted, householdUpdated,
		investEventsImported, investTransferUpdated, investAccountUpdated:
	default:
		return nil
	}
	// finance.account_updated also follows every bank sync (origin «ingest»): a new balance changes
	// no past month beyond what the daily run recomputes (today is computed live), so only a rename
	// or a visibility change by the user rebuilds the history.
	if e.Kind == financeAccountUpdated && e.Origin == originIngest {
		return nil
	}
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := SnapshotArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(rebuildDebounce)
	return h.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		targets := []scope.Scope{owner}
		if e.Visibility == scope.Household {
			ms, err := listMembers(ctx, tx, owner.UserID)
			if err != nil {
				return err
			}
			targets = targets[:0]
			for _, m := range ms {
				targets = append(targets, scope.Scope{UserID: m.ID, HouseholdID: owner.HouseholdID})
			}
		}
		for _, t := range targets {
			if err := queueSnapshot(ctx, h.ins, tx, t, true, &o); err != nil {
				return err
			}
		}
		return nil
	})
}
