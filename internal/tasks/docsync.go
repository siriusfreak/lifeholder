package tasks

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Documents → tasks (roadmap #1): the extracted deadline, the requested action and a Bescheid's
// Einspruch/Widerspruch period of the caller's own documents become to-dos. Per member, in their
// scope, only over documents they own: a private document gives a private to-do, a shared one a
// shared to-do (both members may tick it off). Idempotent by dedupe key per document; a to-do
// the owner dismissed keeps its key, a deleted one leaves a tombstone, so neither comes back.

// DocumentSource reads the caller's own extracted documents for the sync (adapter in
// server over the documents module); copies of one document come once.
type DocumentSource interface {
	OwnDeadlineDocuments(ctx context.Context, s scope.Scope) ([]DeadlineDocument, error)
}

// SourceDocument is the source kind of document to-dos.
const SourceDocument = "document"

// SyncResult counts what a sync changed.
type SyncResult struct {
	Created, Updated, Dismissed int
}

// SyncDocuments brings the caller's document to-dos in line with their documents.
func (s *Service) SyncDocuments(ctx context.Context, sc scope.Scope) (SyncResult, error) {
	var res SyncResult
	if s.documents == nil {
		return res, nil
	}
	docs, err := s.documents.OwnDeadlineDocuments(ctx, sc)
	if err != nil {
		return res, err
	}
	today := s.clock.Now()
	l := s.law(ctx, sc)
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		res = SyncResult{}
		locale, err := ownLocale(ctx, tx)
		if err != nil {
			return err
		}
		wanted := map[string]bool{}
		for _, d := range docs {
			for _, p := range planDocument(d, today, locale, l) {
				wanted[p.Key] = true
				if err := s.syncOne(ctx, tx, sc, d, p, &res); err != nil {
					return err
				}
			}
		}
		if err := s.dismissUnwanted(ctx, tx, sc, docs, wanted, &res); err != nil {
			return err
		}
		return s.carrySeries(ctx, tx, sc, docs, &res)
	})
	return res, err
}

func ownLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if errors.Is(err, pgx.ErrNoRows) {
		return "en", nil
	}
	return l, err
}

// syncOne creates p's to-do, or brings an open one the sync made in line with the document: due
// day, title, visibility, and escalation once a week or less is left. A to-do a person edited
// (title, due day, visibility or priority) keeps what they set; only a document gone private
// still takes it private. A finished or dismissed to-do is left alone.
func (s *Service) syncOne(ctx context.Context, tx pgx.Tx, sc scope.Scope, d DeadlineDocument, p docTask, res *SyncResult) error {
	n := NewTask{Title: p.Title, Notes: p.Notes, Due: p.Due, SourceKind: SourceDocument, SourceID: d.ID, DedupeKey: p.Key,
		Visibility: d.Visibility, Origin: OriginModule, Recurrence: p.Recurrence, Priority: p.Priority, RecurAnchor: p.Anchor}
	n, err := n.normalize()
	if err != nil {
		return err
	}
	t, outcome, err := insertTask(ctx, tx, sc, n, s.clock.Now())
	if err != nil {
		return err
	}
	switch outcome {
	case inserted:
		res.Created++
		e := s.event(t, KindCreated, sc, t.Visibility, "system")
		return s.publisher.Publish(ctx, tx, e)
	case tombstoned:
		return nil
	}
	if t.Status != StatusOpen || t.Origin != OriginModule || t.OwnerID != sc.UserID {
		return nil
	}
	var patch Patch
	changed := false
	if t.Visibility != n.Visibility && (t.EditedAt == nil || n.Visibility == scope.Private) {
		patch.Visibility, changed = &n.Visibility, true
	}
	if t.EditedAt == nil {
		if n.Due != nil && (t.Due == nil || !t.Due.Equal(*n.Due)) && t.Recurrence == RecurNone {
			patch.Due, changed = n.Due, true
		}
		if t.Title != n.Title {
			patch.Title, changed = &n.Title, true
		}
		// Notes the sync wrote before take the new ones: a longer or shorter whole action, a
		// renamed document. A person's notes (edits leave edited_at unset) stay.
		if t.Notes != n.Notes && syncNotes(t.Notes) {
			patch.Notes, changed = &n.Notes, true
		}
		if n.Priority == PriorityHigh && t.Priority != PriorityHigh {
			high := PriorityHigh
			patch.Priority, changed = &high, true
		}
	}
	if !changed {
		return nil
	}
	out, err := updateTask(ctx, tx, t.ID, patch, s.clock.Now())
	if err != nil {
		return err
	}
	res.Updated++
	vis := out.Visibility
	if t.Visibility == scope.Household {
		vis = scope.Household // the household learns that it left
	}
	return s.publisher.Publish(ctx, tx, s.event(out, KindUpdated, sc, vis, "system"))
}

// dismissUnwanted dismisses the open to-dos the sync made for documents that no longer call for
// them (deleted, deadline gone, appeal period over).
func (s *Service) dismissUnwanted(ctx context.Context, tx pgx.Tx, sc scope.Scope, docs []DeadlineDocument, wanted map[string]bool, res *SyncResult) error {
	rows, err := tx.Query(ctx, `SELECT `+taskColumns+` FROM tasks
		WHERE owner_id = lh_user_id() AND source_kind = 'document' AND origin = 'module' AND status = 'open'
		  AND dedupe_key LIKE 'doc.%'`)
	if err != nil {
		return err
	}
	open, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
	if err != nil {
		return err
	}
	known := map[uuid.UUID]bool{}
	oldNews := map[uuid.UUID]bool{}
	claimed := map[uuid.UUID]bool{}
	for _, d := range docs {
		known[d.ID] = true
		oldNews[d.ID] = d.oldOnArrival()
		claimed[d.ID] = d.Claimed
	}
	today := dateOnly(s.clock.Now())
	for _, t := range open {
		base, _, recurring := strings.Cut(t.DedupeKey, "#")
		if wanted[t.DedupeKey] || (recurring && wanted[base]) {
			continue
		}
		// A later occurrence of a recurring to-do stays while its document is there; an appeal
		// to-do whose period is still running stays (the plan drops it only once it is over).
		if recurring && known[t.SourceID] {
			continue
		}
		if strings.HasPrefix(t.DedupeKey, keyDocAppeal) && known[t.SourceID] && t.Due != nil && !t.Due.Before(today) {
			continue
		}
		// An action to-do nobody touched whose document was already out of the 45-day window when
		// it was stored (a re-ingest stored months-old mail today) was never news: it goes.
		staleAtBirth := strings.HasPrefix(t.DedupeKey, keyDocAction) && oldNews[t.SourceID] && t.EditedAt == nil
		generic := strings.HasPrefix(t.DedupeKey, keyDocDeadline) || strings.HasPrefix(t.DedupeKey, keyDocAction)
		if generic && known[t.SourceID] && !staleAtBirth && (!claimed[t.SourceID] || t.EditedAt != nil) {
			// An overdue deadline, or an action whose document left the 45-day window (the window
			// only bounds what is created), stays until the owner closes it; so does one the owner
			// edited when a module claims its document.
			continue
		}
		dismissed := StatusDismissed
		out, err := updateTask(ctx, tx, t.ID, Patch{Status: &dismissed}, s.clock.Now())
		if err != nil {
			return err
		}
		res.Dismissed++
		if err := s.publisher.Publish(ctx, tx, s.event(out, KindUpdated, sc, out.Visibility, "system")); err != nil {
			return err
		}
	}
	return nil
}

// carrySeries carries on the owner's recurring document to-dos whose latest occurrence is done
// but has no successor: the other member ticked it off (nextOccurrence leaves that to the owner,
// so the next occurrence stays the owner's and follows the document's visibility and deletion).
func (s *Service) carrySeries(ctx context.Context, tx pgx.Tx, sc scope.Scope, docs []DeadlineDocument, res *SyncResult) error {
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (series_id) `+taskColumns+` FROM tasks
		WHERE owner_id = lh_user_id() AND source_kind = 'document' AND origin = 'module' AND recurrence IS NOT NULL
		  AND series_id IS NOT NULL AND due_on IS NOT NULL AND dedupe_key LIKE 'doc.%'
		ORDER BY series_id, due_on DESC, created_at DESC`)
	if err != nil {
		return err
	}
	latest, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
	if err != nil {
		return err
	}
	known := map[uuid.UUID]bool{}
	for _, d := range docs {
		known[d.ID] = true
	}
	for _, t := range latest {
		if t.Status != StatusDone || !known[t.SourceID] {
			continue
		}
		created, err := s.nextOccurrenceCreated(ctx, tx, sc, t, false)
		if err != nil {
			return err
		}
		if created {
			res.Created++
		}
	}
	return nil
}

// --- jobs ---

// SyncDocumentsArgs runs one member's documents → tasks sync in their scope. Ids only (§9.2).
type SyncDocumentsArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (SyncDocumentsArgs) Kind() string { return "tasks.sync_documents" }

// unfinished are the states a new request collapses with (River requires these four at least).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SyncDocumentsArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// syncDebounce lets a burst of extractions (a Drive import) collapse into one run.
const syncDebounce = 30 * time.Second

// Syncer is the part of Service the worker needs.
type Syncer interface {
	SyncDocuments(ctx context.Context, sc scope.Scope) (SyncResult, error)
}

// SyncDocumentsWorker runs SyncDocumentsArgs.
type SyncDocumentsWorker struct {
	river.WorkerDefaults[SyncDocumentsArgs]
	svc    Syncer
	logger *slog.Logger
}

// Timeout implements river.Worker: reads and inserts only.
func (w *SyncDocumentsWorker) Timeout(*river.Job[SyncDocumentsArgs]) time.Duration {
	return 2 * time.Minute
}

// Work implements river.Worker.
func (w *SyncDocumentsWorker) Work(ctx context.Context, job *river.Job[SyncDocumentsArgs]) error {
	res, err := w.svc.SyncDocuments(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("document deadline sync failed", err)
	}
	w.logger.InfoContext(ctx, "tasks: document deadlines synced", "created", res.Created, "updated", res.Updated,
		"dismissed", res.Dismissed)
	return nil
}

// SyncAllArgs is the daily fan-out (and the backfill on start).
type SyncAllArgs struct{}

// Kind implements river.JobArgs.
func (SyncAllArgs) Kind() string { return "tasks.sync_documents_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SyncAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// SystemDB is the fan-out's system path (ids only).
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// SyncAllWorker queues one sync per member.
type SyncAllWorker struct {
	river.WorkerDefaults[SyncAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *SyncAllWorker) Work(ctx context.Context, _ *river.Job[SyncAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "tasks: daily document deadline sync per member", `SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SyncDocumentsArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicSyncDocuments runs the fan-out daily (overdue windows and appeal periods move with the
// date) and once at start, which is the backfill over the documents already extracted.
func PeriodicSyncDocuments() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return SyncAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Document event kinds the sync follows (the documents module's contract), and the utilities' claim of a
// document as an energy letter (§9.71: its generic to-dos go).
const (
	documentExtracted = "document.extracted"
	documentUpdated   = "document.updated"
	letterClaimed     = "utilities.letter_claimed"
)

// EventHandler queues the document owner's sync when a document is extracted or changed. A
// document's events are published by its owner (the only one who may change it), so the
// event's owner is the one whose to-dos follow.
type EventHandler struct {
	db  DB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "tasks" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	owner := e.OwnerID
	switch e.Kind {
	case documentExtracted, documentUpdated:
	case letterClaimed:
		// The document's owner's to-dos follow (the claim may come from the other member's read of a
		// shared document); read in the actor's scope, where the document is visible.
		var err error
		if owner, err = h.documentOwner(ctx, e); err != nil || owner == uuid.Nil {
			return err
		}
	case KindCompleted:
		// The other member ticked off a recurring document to-do: its owner's sync carries the
		// series on (carrySeries). Read in the actor's scope, where the shared task is visible.
		var err error
		if owner, err = h.recurringDocumentOwner(ctx, e); err != nil || owner == uuid.Nil || owner == e.OwnerID {
			return err
		}
	default:
		return nil
	}
	sc := scope.Scope{UserID: owner, HouseholdID: e.HouseholdID}
	opts := SyncDocumentsArgs{}.InsertOpts()
	opts.ScheduledAt = h.now().Add(syncDebounce)
	return h.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := h.ins.InsertTx(ctx, tx, SyncDocumentsArgs{ScopedArgs: jobs.Scoped(sc)}, &opts)
		return err
	})
}

// documentOwner is the owner of the document e is about (uuid.Nil when not visible).
func (h *EventHandler) documentOwner(ctx context.Context, e events.Event) (uuid.UUID, error) {
	var owner uuid.UUID
	err := h.db.InScope(ctx, scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT owner_id FROM documents WHERE id = $1`, e.SubjectID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return owner, err
}

// recurringDocumentOwner is the owner of the recurring document to-do e is about (uuid.Nil when
// e's task is something else or gone).
func (h *EventHandler) recurringDocumentOwner(ctx context.Context, e events.Event) (uuid.UUID, error) {
	var owner uuid.UUID
	err := h.db.InScope(ctx, scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT owner_id FROM tasks
			WHERE id = $1 AND source_kind = 'document' AND origin = 'module' AND recurrence IS NOT NULL`, e.SubjectID).Scan(&owner)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return owner, err
}

// DocumentDerived keeps document to-dos in step with their document in the same transaction
// (§9.1): main adds it to documents.Deps.Derived. A document made private takes its open to-dos
// private at once (the other members no longer see them); a deleted document's open to-dos are dismissed.
// Besides its own doc.* to-dos this covers the tax module's Einspruch to-do of a Steuerbescheid
// (tax.einspruch:<document>, §9.37), whose notes carry the notice's figures.
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != SourceDocument {
		return nil
	}
	// A private to-do has no assignee (tasks_assignee_check).
	_, err := tx.Exec(ctx, `UPDATE tasks SET visibility = $2,
			assignee_id = CASE WHEN $2 = 'private' THEN NULL ELSE assignee_id END,
			rotation = CASE WHEN $2 = 'private' THEN 'none' ELSE rotation END,
			rotation_members = CASE WHEN $2 = 'private' THEN NULL ELSE rotation_members END
		WHERE source_kind = 'document' AND source_id = $1 AND owner_id = lh_user_id() AND origin = 'module'
		  AND (dedupe_key LIKE 'doc.%' OR dedupe_key LIKE 'tax.einspruch:%' OR starts_with(dedupe_key, $3))
		  AND visibility <> $2`, id, string(v), port.FollowDocumentPrefix)
	return err
}

// documentTaskScope is the to-dos that follow a document (see DeleteSubject).
const documentTaskScope = `source_kind = 'document' AND source_id = $1 AND owner_id = lh_user_id() AND origin = 'module'
		  AND (dedupe_key LIKE 'doc.%' OR dedupe_key LIKE 'tax.einspruch:%' OR starts_with(dedupe_key, $2))`

// OpenSubjectTasks implements documents.TaskReopener: the open to-dos DeleteSubject would dismiss
// (a duplex merge records them so its undo can reopen them, §9.69).
func (DocumentDerived) OpenSubjectTasks(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) ([]uuid.UUID, error) {
	if subjectKind != SourceDocument {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT id FROM tasks WHERE `+documentTaskScope+` AND status = 'open' ORDER BY id`,
		id, port.FollowDocumentPrefix)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// ReopenDismissed implements documents.TaskReopener: of ids, the owner's to-dos still dismissed at
// exactly at (by the merge that dismissed them, not by a person later) are open again.
func (DocumentDerived) ReopenDismissed(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, at time.Time) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE tasks SET status = 'open', completed_at = NULL
		WHERE id = ANY($1) AND owner_id = lh_user_id() AND status = 'dismissed' AND completed_at = $2`, ids, at)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != SourceDocument {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE tasks SET status = 'dismissed', completed_at = now()
		WHERE source_kind = 'document' AND source_id = $1 AND owner_id = lh_user_id() AND origin = 'module'
		  AND (dedupe_key LIKE 'doc.%' OR dedupe_key LIKE 'tax.einspruch:%' OR starts_with(dedupe_key, $2))
		  AND status = 'open'`, id, port.FollowDocumentPrefix)
	return err
}

// syncNotesRe is the shape of the notes planDocument writes: the «Документ: …» line, alone or after
// the whole action (white space squashed, so on one line).
var syncNotesRe = regexp.MustCompile(`^(?:[^\n]+\n\n)?(?:Документ|Document): [^\n]*$`)

// syncNotes reports whether notes are empty or were written by the document sync.
func syncNotes(notes string) bool {
	return notes == "" || syncNotesRe.MatchString(notes)
}
