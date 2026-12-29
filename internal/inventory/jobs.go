package inventory

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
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
func (CheckArgs) Kind() string { return "inventory.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// checkDebounce lets a burst of edits or order updates collapse into one run.
const checkDebounce = 30 * time.Second

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// queueCheck queues the member's run; when it collapsed into a run working right now, the follow-up.
func queueCheck(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, CheckArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

// CheckResult says what a run changed.
type CheckResult struct {
	Warranties int
	Task       bool
}

// Check refreshes the warranty dates of the member's items taken from orders, their opted-in private
// amounts and, when they hold the household's settings, the Hausrat to-do.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	var orders map[uuid.UUID]SourceOrder
	if s.src.Orders != nil {
		os, err := s.src.Orders.InventoryOrders(ctx, sc)
		if err != nil {
			return res, err
		}
		orders = make(map[uuid.UUID]SourceOrder, len(os))
		for _, o := range os {
			orders[o.OrderID] = o
		}
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if orders != nil {
			items, err := listItems(ctx, tx, true, nil)
			if err != nil {
				return err
			}
			for _, it := range items {
				if it.OrderID == nil {
					continue
				}
				o, ok := orders[*it.OrderID]
				if !ok {
					continue
				}
				changed := false
				// The order's owner alone sees its returns and its mail; they record both on any visible
				// item from it (a household item the spouse took over too).
				if o.OwnerID == sc.UserID {
					c, err := setOrderFacts(ctx, tx, it.ID, o.Returned, o.ExtractionID)
					if err != nil {
						return err
					}
					changed = c
				}
				if it.OwnerID == sc.UserID && it.WarrantySource != WarrantyManual {
					c, err := setOrderWarranty(ctx, tx, it.ID, o.WarrantyUntil, o.GarantieUntil)
					if err != nil {
						return err
					}
					if c {
						res.Warranties++
						changed = true
					}
				}
				if changed {
					if err := s.publish(ctx, tx, sc, KindItemChanged, SubjectItem, it.ID, it.Visibility); err != nil {
						return err
					}
				}
			}
		}
		return refreshOwnShare(ctx, tx)
	})
	if err != nil {
		return res, err
	}
	res.Task, err = s.syncHausratTask(ctx, sc)
	return res, err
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
		return jobs.Safe("inventory check failed", err)
	}
	w.logger.InfoContext(ctx, "inventory: checked", "warranties", res.Warranties, "task", res.Task)
	return nil
}

// PeriodicArgs is the daily run: one CheckArgs per member. It also runs on start (the backfill).
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "inventory.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PeriodicWorker fans out over the members.
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "inventory: daily warranty refresh and Hausrat check per member",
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
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 5},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// The shipments module's events (its contract; ids only cross): an order's delivery day or Garantie
// changed, so the warranty dates of items taken from it may move; a return started or was decided,
// so an item taken from that order may have gone back.
const (
	shipmentPurchaseUpdated = "shipment.purchase_updated"
	shipmentReturnUpdated   = "shipment.return_updated"
)

// EventHandler queues the event owner's check when one of their orders or returns changed.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "inventory" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if e.Kind != shipmentPurchaseUpdated && e.Kind != shipmentReturnUpdated {
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := CheckArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(checkDebounce)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error { return queueCheck(ctx, h.ins, tx, s, &o) })
}
