package shipments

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

// unfinishedStates are the job states a new sync request collapses with; a request arriving while a
// run works queues the follow-up run (PurchaseSyncArgs.Rerun) so nothing is missed.
var unfinishedStates = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// PurchaseSyncArgs runs one member's purchases sync (Service.SyncPurchases) in their scope. Ids only.
type PurchaseSyncArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
	// Now marks a run the owner asked for («check now», a decision): unique apart from the
	// debounced one, so a run scheduled minutes ahead does not swallow it.
	Now bool `json:"now,omitempty"`
}

// Kind implements river.JobArgs.
func (PurchaseSyncArgs) Kind() string { return "shipments.sync_purchases" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchaseSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinishedStates}}
}

// purchaseDebounce lets a burst of mail or bank imports collapse into one run.
const purchaseDebounce = 2 * time.Minute

// queuePurchaseSync enqueues the member's run (at = nil: now, the owner's own request), and a
// follow-up run when one is already working.
func queuePurchaseSync(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, at *time.Time) error {
	opts := PurchaseSyncArgs{}.InsertOpts()
	if at != nil {
		opts.ScheduledAt = *at
	}
	now := at == nil
	res, err := ins.InsertTx(ctx, tx, PurchaseSyncArgs{ScopedArgs: jobs.Scoped(sc), Now: now}, &opts)
	if err != nil || res == nil || !res.UniqueSkippedAsDuplicate || res.Job == nil || res.Job.State != rivertype.JobStateRunning {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, PurchaseSyncArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true, Now: now}, &opts)
	return err
}

// PurchaseSyncer is the part of Service the worker needs.
type PurchaseSyncer interface {
	SyncPurchases(ctx context.Context, sc scope.Scope) (PurchaseRun, error)
}

// PurchaseSyncWorker runs PurchaseSyncArgs.
type PurchaseSyncWorker struct {
	river.WorkerDefaults[PurchaseSyncArgs]
	svc    PurchaseSyncer
	logger *slog.Logger
	// running serialises a member's run and its follow-up run.
	running sync.Map // uuid.UUID -> *sync.Mutex
}

// Timeout implements river.Worker.
func (w *PurchaseSyncWorker) Timeout(*river.Job[PurchaseSyncArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *PurchaseSyncWorker) Work(ctx context.Context, job *river.Job[PurchaseSyncArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	run, err := w.svc.SyncPurchases(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("purchases sync failed", err)
	}
	w.logger.InfoContext(ctx, "shipments: purchases synced", "orders", run.Orders, "orders_changed", run.OrdersChanged,
		"returns", run.Returns, "refunded", run.Refunded, "overdue", run.Overdue)
	return nil
}

// PurchasePeriodicArgs is the daily run: one PurchaseSyncArgs per member. It also runs on start,
// which makes it the backfill, and it is what turns a waiting return into an overdue one.
type PurchasePeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PurchasePeriodicArgs) Kind() string { return "shipments.sync_purchases_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PurchasePeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PurchasePeriodicWorker fans out over the members (ids only on the system path).
type PurchasePeriodicWorker struct {
	river.WorkerDefaults[PurchasePeriodicArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PurchasePeriodicWorker) Timeout(*river.Job[PurchasePeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *PurchasePeriodicWorker) Work(ctx context.Context, _ *river.Job[PurchasePeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "shipments: daily purchases sync (orders, returns, refunds) per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return PurchaseSyncArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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

func purchasePeriodic(loc *time.Location) *river.PeriodicJob {
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 7, mins: 50},
		func() (river.JobArgs, *river.InsertOpts) { return PurchasePeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

// Event kinds of other modules the purchases react to (their contracts; ids only cross).
const (
	mailClassifiedKind    = "mail.email_classified"
	mailOrderExtracted    = "mail.order_extracted"
	financeTxImported     = "finance.transaction_imported"
	financeTxCategorized  = "finance.transaction_categorized"
	financeAccountDeleted = "finance.account_deleted"
)

// PurchaseHandler is the dispatcher handler: new mail (an order, a return or refund mail), new
// bookings (a refund credit) and parcels coming back queue the owner's sync (debounced). A shared
// booking queues every member's run.
type PurchaseHandler struct {
	svc *Service
	db  ModuleDB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = PurchaseHandler{}

// Name implements events.Handler.
func (PurchaseHandler) Name() string { return "shipments.purchases" }

// HandleEvent implements events.Handler.
func (h PurchaseHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if !h.svc.PurchasesBound() {
		return nil
	}
	household := false
	switch e.Kind {
	case mailClassifiedKind, mailOrderExtracted:
	case KindStatusChanged:
	case financeTxImported, financeTxCategorized, financeAccountDeleted:
		household = e.Visibility == scope.Household
	default:
		return nil
	}
	at := h.now().Add(purchaseDebounce)
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	if !household {
		return h.db.InScope(ctx, owner, func(tx pgx.Tx) error { return queuePurchaseSync(ctx, h.ins, tx, owner, &at) })
	}
	return h.db.AsSystem(ctx, "shipments: purchases sync for each member after a shared booking changed", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, household_id FROM users WHERE household_id = $1`, e.HouseholdID)
		if err != nil {
			return err
		}
		members, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (scope.Scope, error) {
			var s scope.Scope
			err := r.Scan(&s.UserID, &s.HouseholdID)
			return s, err
		})
		if err != nil {
			return err
		}
		for _, m := range members {
			if err := queuePurchaseSync(ctx, h.ins, tx, m, &at); err != nil {
				return err
			}
		}
		return nil
	})
}
