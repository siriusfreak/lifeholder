package finance

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MatchReceiptsArgs runs the receipt matcher for one member, in their scope. It is idempotent (a
// full recompute that writes only what changed), so the event handler, the daily upkeep (which
// also backfills after a deploy) and manual resets all just queue it.
type MatchReceiptsArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (MatchReceiptsArgs) Kind() string { return "finance.match_receipts" }

// InsertOpts implements river.JobArgsWithInsertOpts. A request collapses with a queued or running
// job of the member; one that arrives while the job runs is caught by the job itself (NewerInput),
// which then runs once more.
func (MatchReceiptsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// matchDebounce lets a sync's or a mail backfill's burst of events collapse into one run.
const matchDebounce = 20 * time.Second

func debounced(now time.Time) *river.InsertOpts {
	o := MatchReceiptsArgs{}.InsertOpts()
	o.ScheduledAt = now.Add(matchDebounce)
	return &o
}

// MatchReceiptsWorker runs MatchReceiptsArgs.
type MatchReceiptsWorker struct {
	river.WorkerDefaults[MatchReceiptsArgs]
	svc *ReceiptService
	// klarna plans the splits of Klarna lump debits after the matching (may be nil).
	klarna *KlarnaService
}

// Timeout implements river.Worker.
func (w *MatchReceiptsWorker) Timeout(*river.Job[MatchReceiptsArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *MatchReceiptsWorker) Work(ctx context.Context, job *river.Job[MatchReceiptsArgs]) error {
	_, start, err := w.svc.match(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("receipt matching failed", err)
	}
	// Klarna debits that name no shop, split by the orders the owner's Klarna mails say they paid
	// (klarna.go): after the matching, whose verdicts tell which receipts are taken. Idempotent by
	// plan group, so the daily upkeep's run is also the backfill.
	if st, err := w.klarna.Plan(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("klarna split planning failed", err)
	} else if st.Debits > 0 && w.klarna.logger != nil {
		w.klarna.logger.InfoContext(ctx, "finance: klarna lump debits", "debits", st.Debits, "planned", st.Planned,
			"already", st.Open, "unmatched", st.Unmatched, "reasons", st.Reasons)
	}
	newer, err := w.svc.NewerInput(ctx, job.Args.Scope(), start)
	if err != nil {
		return jobs.Safe("receipt matching check failed", err)
	}
	// Bounded: a job keeps running again for at most rerunWindow (the daily upkeep catches up on
	// anything a run could not settle).
	if newer && time.Since(job.CreatedAt) < rerunWindow {
		return river.JobSnooze(matchDebounce)
	}
	return nil
}

// rerunWindow bounds how long one matching job keeps snoozing to catch input that arrived mid-run.
const rerunWindow = 15 * time.Minute

// Mail and documents event kinds the matcher follows (their namespaces; ids only cross).
const (
	mailReceiptExtracted = "mail.receipt_extracted"
	mailOrderExtracted   = "mail.order_extracted"
	mailInvoiceExtracted = "mail.invoice_extracted"
	documentExtracted    = "document.extracted"
	documentUpdated      = "document.updated"
	documentDeleted      = "document.deleted"
)

// ReceiptHandler queues matching when something it depends on arrives: a receipt, order or invoice
// extracted from mail or a document extracted, re-titled, shared or deleted (its owner's matching),
// a new booking or a re-shared account (the matching of everyone who sees it: the owner, plus the
// other member for a shared account).
type ReceiptHandler struct {
	db  ModuleDB
	ins JobClient
	now func() time.Time
}

// Name implements events.Handler.
func (h *ReceiptHandler) Name() string { return "finance.receipts" }

// HandleEvent implements events.Handler.
func (h *ReceiptHandler) HandleEvent(ctx context.Context, e events.Event) error {
	switch e.Kind {
	case mailReceiptExtracted, mailOrderExtracted, mailInvoiceExtracted, documentExtracted, documentUpdated, documentDeleted:
		return h.forOwner(ctx, e)
	case KindTxImported, KindTxRenamed:
		if e.Visibility == scope.Household {
			return h.forHousehold(ctx, e)
		}
		return h.forOwner(ctx, e)
	case KindAccountUpdated:
		// Shared or unshared: the other member gains or loses bookings to match against.
		return h.forHousehold(ctx, e)
	}
	return nil
}

func (h *ReceiptHandler) forOwner(ctx context.Context, e events.Event) error {
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := h.ins.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(s)}, debounced(h.now()))
		return err
	})
}

// forHousehold queues a run per member; the system path only lists the members (ids), each run
// reads in its member's own scope (§9.1).
func (h *ReceiptHandler) forHousehold(ctx context.Context, e events.Event) error {
	return h.db.AsSystem(ctx, "finance: match receipts of each member against a shared booking", func(tx pgx.Tx) error {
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
		params := make([]river.InsertManyParams, len(targets))
		for i, t := range targets {
			params[i] = river.InsertManyParams{Args: MatchReceiptsArgs{ScopedArgs: jobs.Scoped(t.Scope)},
				InsertOpts: debounced(h.now())}
		}
		_, err = h.ins.InsertManyTx(ctx, tx, params)
		return err
	})
}

// handlers runs several event handlers as one (the module offers one EventHandler).
type handlers []events.Handler

// Name implements events.Handler.
func (hs handlers) Name() string { return "finance" }

// HandleEvent implements events.Handler: every handler sees the event; errors are joined.
func (hs handlers) HandleEvent(ctx context.Context, e events.Event) error {
	var errs []error
	for _, h := range hs {
		if err := h.HandleEvent(ctx, e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
