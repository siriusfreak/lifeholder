package subscriptions

import (
	"context"
	"encoding/json"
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

// unfinished are the job states a new request collapses with. River requires available, pending,
// running and scheduled in a custom set (it rejects the insert otherwise), so a request that arrives
// while a run works cannot queue the same args again; it queues the follow-up run instead
// (DetectArgs.Rerun, see queueDetect).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// DetectArgs runs one member's detection (Service.Refresh) in their scope. Ids only. Rerun marks
// the follow-up run queued while the member's run was working: it has its own uniqueness slot, so
// input that arrives mid-run is never lost, and the worker serialises the two runs per member.
type DetectArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (DetectArgs) Kind() string { return "subscriptions.detect" }

// InsertOpts implements river.JobArgsWithInsertOpts: a request collapses with a queued one; one
// arriving while a run works queues the follow-up run (queueDetect).
func (DetectArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// detectDebounce lets a bank sync's or a mail backfill's burst of events collapse into one run.
const detectDebounce = time.Minute

func debounced(now time.Time) *river.InsertOpts {
	o := DetectArgs{}.InsertOpts()
	o.ScheduledAt = now.Add(detectDebounce)
	return &o
}

// queueDetect queues the member's detection run; when the request collapsed into a run that is
// working right now, it queues the follow-up run (which collapses with an already queued one).
func queueDetect(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, DetectArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, DetectArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

func runningDuplicate(res *rivertype.JobInsertResult) bool {
	return res != nil && res.UniqueSkippedAsDuplicate && res.Job != nil && res.Job.State == rivertype.JobStateRunning
}

// Refresher is the part of Service the worker needs.
type Refresher interface {
	Refresh(ctx context.Context, sc scope.Scope) (RefreshResult, error)
}

// DetectWorker runs DetectArgs.
type DetectWorker struct {
	river.WorkerDefaults[DetectArgs]
	svc    Refresher
	logger *slog.Logger
	// running serialises a member's run and its follow-up run (one replica; River's uniqueness
	// keeps each of the two to one job).
	running sync.Map // uuid.UUID -> *sync.Mutex
}

// Timeout implements river.Worker.
func (w *DetectWorker) Timeout(*river.Job[DetectArgs]) time.Duration { return 5 * time.Minute }

// Work implements river.Worker.
func (w *DetectWorker) Work(ctx context.Context, job *river.Job[DetectArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	res, err := w.svc.Refresh(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("subscription detection failed", err)
	}
	w.logger.InfoContext(ctx, "subscriptions: detection run", "detected", res.Detected, "updated", res.Updated,
		"events", res.Events, "signals", res.Signals, "merged", res.Merged, "unmerged", res.Unmerged, "linked", res.Linked)
	// The charges are up to date: the shared subscriptions' matching follows (daily too, as the
	// detection runs daily). Best effort: the next detection queues it again.
	if q, ok := w.svc.(poolQueuer); ok {
		if err := q.RequestPoolMatch(ctx, job.Args.Scope()); err != nil {
			w.logger.WarnContext(ctx, "subscriptions: queueing the pool matching failed", "error", err)
		}
	}
	return nil
}

type poolQueuer interface {
	RequestPoolMatch(ctx context.Context, sc scope.Scope) error
}

// PoolArgs runs one member's matching of the shared subscriptions' payments (Service.MatchPools) in
// their scope. Ids only. Rerun: the follow-up run queued while a run works (as DetectArgs).
type PoolArgs struct {
	jobs.ScopedArgs
	Rerun bool `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (PoolArgs) Kind() string { return "subscriptions.pool" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PoolArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// poolDebounce lets a detection run's and a person's burst of changes collapse into one run.
const poolDebounce = time.Minute

// queuePool queues the member's matching run (opts nil: at once); when it collapsed into a run
// working right now, the follow-up run.
func queuePool(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, opts *river.InsertOpts) error {
	res, err := ins.InsertTx(ctx, tx, PoolArgs{ScopedArgs: jobs.Scoped(sc)}, opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, PoolArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, opts)
	return err
}

// queuePoolHousehold queues the debounced pool run of every member of the caller's household (users
// are visible within it): a subscription whose visibility changed settles both sides at once.
func queuePoolHousehold(ctx context.Context, ins Inserter, tx pgx.Tx, now time.Time) error {
	rows, err := tx.Query(ctx, `SELECT id, household_id FROM users WHERE household_id = lh_household_id()`)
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
	o := PoolArgs{}.InsertOpts()
	o.ScheduledAt = now.Add(poolDebounce)
	for _, m := range members {
		if err := queuePool(ctx, ins, tx, m, &o); err != nil {
			return err
		}
	}
	return nil
}

// PoolMatcher is the part of Service the pool worker needs.
type PoolMatcher interface {
	MatchPools(ctx context.Context, sc scope.Scope) (PoolResult, error)
}

// PoolWorker runs PoolArgs.
type PoolWorker struct {
	river.WorkerDefaults[PoolArgs]
	svc     PoolMatcher
	logger  *slog.Logger
	running sync.Map // uuid.UUID -> *sync.Mutex: a member's run and its follow-up, one at a time
}

// Timeout implements river.Worker.
func (w *PoolWorker) Timeout(*river.Job[PoolArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *PoolWorker) Work(ctx context.Context, job *river.Job[PoolArgs]) error {
	mu, _ := w.running.LoadOrStore(job.Args.UserID, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	res, err := w.svc.MatchPools(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("subscription pool matching failed", err)
	}
	w.logger.InfoContext(ctx, "subscriptions: pool matching", "pools", res.Pools, "matched", res.Matched,
		"released", res.Released, "tasks", res.Tasks)
	return nil
}

// PeriodicArgs is the daily run: one DetectArgs per member. It also runs on start, which makes it
// the backfill over existing bookings and mail after a deploy (and applies what a new detection
// version does, like merging duplicates, to the stored rows).
//
// Version is the detection's version (detectVersion): the hourly uniqueness is by args, so the
// run on start of a deploy that changes the detection is never swallowed by a run of the previous
// version inserted earlier in the same hour.
type PeriodicArgs struct {
	Version int `json:"version,omitempty"`
}

// detectVersion: bump it when a deploy must re-run the detection over existing rows at once.
// 2: merged duplicates (bank ↔ mail, PayPal-wrapped ↔ direct), named PayPal/Klarna bookings.
// 3: same-merchant subscriptions split by price, phase and order (two creators on Patreon), the
// merge rule's ±2 % amount and cadence agreement (stale automatic merges undone), receipt products.
// 4: contract documents linked in evidence_links (old subscription_documents rows moved there).
const detectVersion = 4

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "subscriptions.periodic" }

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

// fanOutUsers lists the members (ids only); every row is read later in the member's own scope.
const fanOutUsers = `SELECT id, id, household_id FROM users`

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "subscriptions: daily detection per member", fanOutUsers,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return DetectArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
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
	return []*river.PeriodicJob{river.NewPeriodicJob(dailyAt{loc: loc, hour: 8, mins: 0},
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{Version: detectVersion}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}

// Event kinds of other modules the detection follows (their contracts; ids only cross).
const (
	financeTxImported     = "finance.transaction_imported"
	financeTxRenamed      = "finance.transaction_renamed"
	financeAccountUpdated = "finance.account_updated"
	financeAccountDeleted = "finance.account_deleted"
	financeReceiptMatched = "finance.receipt_matched"
	// financeTxCategorized with source «pair»: the cross-account pairing made a booking a transfer
	// between own accounts (or undid that), so a subscription paid through PayPal moves to the
	// PayPal-side booking at once, not with the next daily run.
	financeTxCategorized  = "finance.transaction_categorized"
	mailReceiptExtracted  = "mail.receipt_extracted"
	mailInvoiceExtracted  = "mail.invoice_extracted"
	mailClassified        = "mail.email_classified"
	mailExtractionUpdated = "mail.extraction_updated"
	// A contract or insurance document was read or changed: the owner's run links it.
	documentExtracted = "document.extracted"
	documentUpdated   = "document.updated"
)

// householdMembers lists a household's members for the fan-out (ids only).
const householdMembers = `SELECT id, id, household_id FROM users WHERE household_id = $1`

// EventHandler queues detection when its input changes: the owner's run for their bookings, mail
// and receipts; every member's run for a shared booking or a re-shared account.
type EventHandler struct {
	db  ModuleDB
	ins JobClient
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "subscriptions" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case financeTxImported, financeTxRenamed, financeReceiptMatched, mailReceiptExtracted, mailInvoiceExtracted,
		mailClassified, mailExtractionUpdated, documentExtracted, documentUpdated:
		if e.Visibility == scope.Household && (e.Kind == financeTxImported || e.Kind == financeTxRenamed || e.Kind == documentUpdated) {
			return h.forHousehold(ctx, e)
		}
		return h.forOwner(ctx, e)
	case financeAccountUpdated, financeAccountDeleted:
		return h.forHousehold(ctx, e)
	case KindUpdated, KindPoolUpdated:
		// A person changed a subscription (its price, its sharing) or its pool: the dues moved, and
		// the other member's run (the owner's to-dos) follows an edit the other one made.
		if e.Origin == "ingest" { // the detection's and the matching's own changes: no loop
			return nil
		}
		return h.poolFor(ctx, e)
	case financeTxCategorized:
		var p struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(e.Payload, &p) != nil || p.Source != "pair" {
			return nil
		}
		if e.Visibility == scope.Household {
			return h.forHousehold(ctx, e)
		}
		return h.forOwner(ctx, e)
	}
	return nil
}

func (h *EventHandler) forOwner(ctx context.Context, e events.Event) error {
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return queueDetect(ctx, h.ins, tx, s, debounced(h.now()))
	})
}

func (h *EventHandler) forHousehold(ctx context.Context, e events.Event) error {
	return h.db.AsSystem(ctx, "subscriptions: detect for each member after a shared booking or account change", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, e.HouseholdID)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (jobs.Target, error) {
			var t jobs.Target
			err := r.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID)
			return t, err
		})
		if err != nil || len(targets) == 0 {
			return err
		}
		for _, t := range targets {
			if err := queueDetect(ctx, h.ins, tx, t.Scope, debounced(h.now())); err != nil {
				return err
			}
		}
		return nil
	})
}

// poolFor queues the pool matching of the event's owner, and of every member for a shared
// subscription (both manage its pool).
func (h *EventHandler) poolFor(ctx context.Context, e events.Event) error {
	o := PoolArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(poolDebounce)
	if e.Visibility != scope.Household {
		s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
		return h.db.InScope(ctx, s, func(tx pgx.Tx) error { return queuePool(ctx, h.ins, tx, s, &o) })
	}
	return h.db.AsSystem(ctx, "subscriptions: pool matching for each member after a shared subscription changed", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, e.HouseholdID)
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
			if err := queuePool(ctx, h.ins, tx, t.Scope, &o); err != nil {
				return err
			}
		}
		return nil
	})
}
