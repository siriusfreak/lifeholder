package utilities

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// LetterArgs reads one document as an energy letter (Service.ReadLetter) in its owner's scope. Ids only (§9.2).
type LetterArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
	Rerun      bool      `json:"rerun,omitempty"`
}

// Kind implements river.JobArgs.
func (LetterArgs) Kind() string { return "utilities.letter" }

// InsertOpts implements river.JobArgsWithInsertOpts: the live LLM queue (as documents.extract), once per
// document while one is waiting.
func (LetterArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueLLMLive, MaxAttempts: 6, Priority: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// LetterReader is the part of Service the letter worker needs.
type LetterReader interface {
	ReadLetter(ctx context.Context, sc scope.Scope, docID uuid.UUID, rerun bool) (string, error)
}

// LetterWorker runs LetterArgs.
type LetterWorker struct {
	river.WorkerDefaults[LetterArgs]
	svc    LetterReader
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *LetterWorker) Timeout(*river.Job[LetterArgs]) time.Duration { return 3 * time.Minute }

// Work implements river.Worker.
func (w *LetterWorker) Work(ctx context.Context, job *river.Job[LetterArgs]) error {
	out, err := w.svc.ReadLetter(ctx, job.Args.Scope(), job.Args.DocumentID, job.Args.Rerun)
	if errors.Is(err, llm.ErrBudgetExceeded) {
		// Today's LLM budget is spent: later, instead of losing the letter.
		return river.JobSnooze(time.Hour)
	}
	if err != nil {
		return jobs.Safe("utilities letter failed", err)
	}
	w.logger.InfoContext(ctx, "utilities: letter", "outcome", out)
	return nil
}

// LettersBackfillArgs queues the pass over the member's documents of the last three years (Service.Backfill).
type LettersBackfillArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (LettersBackfillArgs) Kind() string { return "utilities.letters_backfill" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (LettersBackfillArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// Backfiller is the part of Service the backfill worker needs.
type Backfiller interface {
	Backfill(ctx context.Context, sc scope.Scope) (int, error)
}

// LettersBackfillWorker runs LettersBackfillArgs.
type LettersBackfillWorker struct {
	river.WorkerDefaults[LettersBackfillArgs]
	svc    Backfiller
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *LettersBackfillWorker) Timeout(*river.Job[LettersBackfillArgs]) time.Duration {
	return 2 * time.Minute
}

// Work implements river.Worker.
func (w *LettersBackfillWorker) Work(ctx context.Context, job *river.Job[LettersBackfillArgs]) error {
	n, err := w.svc.Backfill(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("utilities letters backfill failed", err)
	}
	w.logger.InfoContext(ctx, "utilities: letters backfill", "queued", n)
	return nil
}

// LettersStartArgs fans out the one-time backfill on start: one LettersBackfillArgs per member whose backfill
// never ran (utility_member_state.letters_backfill_at).
type LettersStartArgs struct{}

// Kind implements river.JobArgs.
func (LettersStartArgs) Kind() string { return "utilities.letters_start" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (LettersStartArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// LettersStartWorker fans out.
type LettersStartWorker struct {
	river.WorkerDefaults[LettersStartArgs]
	db    ModuleDB
	ins   jobs.ManyInserter
	ready bool // the pass is available (LLM and documents)
}

// Timeout implements river.Worker.
func (w *LettersStartWorker) Timeout(*river.Job[LettersStartArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *LettersStartWorker) Work(ctx context.Context, _ *river.Job[LettersStartArgs]) error {
	if !w.ready {
		return nil
	}
	_, err := jobs.FanOut(ctx, w.db, w.ins, "utilities: one-time energy-letter backfill per member",
		`SELECT u.id, u.id, u.household_id FROM users u
		 WHERE NOT EXISTS (SELECT 1 FROM utility_member_state s WHERE s.owner_id = u.id AND s.letters_backfill_at IS NOT NULL)`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return LettersBackfillArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// Document event kinds the letter pass follows (the documents module's contract).
var letterEvents = map[string]bool{"document.extracted": true, "document.updated": true}

// queueLetter queues the pass over the event's document in its owner's scope, after the event (a burst of
// page edits collapses into one job).
func (h *EventHandler) queueLetter(ctx context.Context, e events.Event) error {
	if !h.lettersReady || e.SubjectID == uuid.Nil {
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	o := LetterArgs{}.InsertOpts()
	o.ScheduledAt = h.now().Add(time.Minute)
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := h.ins.InsertTx(ctx, tx, LetterArgs{ScopedArgs: jobs.Scoped(s), DocumentID: e.SubjectID}, &o)
		return err
	})
}

// letterDeleted republishes utilities.updated after a document's letters went with it (the FK).
func (h *EventHandler) letterDeleted(ctx context.Context, e events.Event) error {
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var any bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM utility_contracts)`).Scan(&any); err != nil || !any {
			return err
		}
		if h.publisher == nil {
			return nil
		}
		return h.publisher.Publish(ctx, tx, events.Event{Kind: KindUpdated, SubjectKind: SubjectContract, SubjectID: e.SubjectID,
			OwnerID: e.OwnerID, HouseholdID: e.HouseholdID, Visibility: e.Visibility, Origin: "system"}.CausedBy(e))
	})
}
