package mail

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SyncAllWorker fans out the periodic sync: it enumerates (id, owner_id, household_id) of active
// accounts holding the Gmail scope on the system path and queues one scoped sync each. Nothing
// else is read without RLS.
type SyncAllWorker struct {
	river.WorkerDefaults[SyncAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewSyncAllWorker builds the worker.
func NewSyncAllWorker(db SystemDB, ins jobs.ManyInserter) *SyncAllWorker {
	return &SyncAllWorker{db: db, ins: ins}
}

const fanOutQuery = `SELECT id, owner_id, household_id FROM google_accounts
	WHERE status = 'active' AND 'https://www.googleapis.com/auth/gmail.modify' = ANY(scopes)`

// Work implements river.Worker.
func (w *SyncAllWorker) Work(ctx context.Context, _ *river.Job[SyncAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "mail: gmail sync fan-out per linked account", fanOutQuery,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SyncAccountArgs{ScopedArgs: jobs.Scoped(t.Scope), AccountID: t.ID}, nil
		})
	return err
}

// PeriodicSync is the periodic job definition.
func PeriodicSync(interval time.Duration) *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(interval),
		func() (river.JobArgs, *river.InsertOpts) { return SyncAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// SyncAccountWorker runs SyncAccountArgs.
type SyncAccountWorker struct {
	river.WorkerDefaults[SyncAccountArgs]
	syncer *Syncer
}

// Timeout implements river.Worker: a history page after a long pause can hold hundreds of messages.
func (w *SyncAccountWorker) Timeout(*river.Job[SyncAccountArgs]) time.Duration {
	return 10 * time.Minute
}

// Work implements river.Worker.
func (w *SyncAccountWorker) Work(ctx context.Context, job *river.Job[SyncAccountArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	return w.syncer.SyncAccount(ctx, s, job.Args.AccountID)
}

// BackfillWorker runs BackfillArgs.
type BackfillWorker struct {
	river.WorkerDefaults[BackfillArgs]
	syncer *Syncer
}

// Timeout implements river.Worker.
func (w *BackfillWorker) Timeout(*river.Job[BackfillArgs]) time.Duration { return 10 * time.Minute }

// Work implements river.Worker.
func (w *BackfillWorker) Work(ctx context.Context, job *river.Job[BackfillArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	return w.syncer.Backfill(ctx, s, job.Args)
}

// ExtendHistoryWorker runs ExtendHistoryArgs.
type ExtendHistoryWorker struct {
	river.WorkerDefaults[ExtendHistoryArgs]
	syncer *Syncer
}

// Timeout implements river.Worker.
func (w *ExtendHistoryWorker) Timeout(*river.Job[ExtendHistoryArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *ExtendHistoryWorker) Work(ctx context.Context, job *river.Job[ExtendHistoryArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	return w.syncer.ExtendHistory(ctx, s, job.Args.AccountID)
}

// householdFanOut selects the household's syncing accounts: (id, owner_id, household_id) only.
const householdFanOut = fanOutQuery + ` AND household_id = $1`

// HistoryHandler reacts to identity.household_updated: when the "load data since" date moved
// earlier, every Gmail account of the household (either member's) gets an ExtendHistoryArgs job
// in its owner's scope. The other member's accounts are invisible in the publisher's scope, so
// they are enumerated on the system path, ids only (§9.1).
type HistoryHandler struct {
	db  SystemDB
	ins jobs.ManyInserter
}

// NewHistoryHandler builds the handler.
func NewHistoryHandler(db SystemDB, ins jobs.ManyInserter) *HistoryHandler {
	return &HistoryHandler{db: db, ins: ins}
}

// Name implements events.Handler.
func (h *HistoryHandler) Name() string { return "mail.history_start" }

// HandleEvent implements events.Handler. Idempotent: the jobs are unique per account while pending,
// and a repeated catch-up finds nothing left to do.
func (h *HistoryHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if !identport.MovedEarlier(e) {
		return nil
	}
	return h.db.AsSystem(ctx, "mail: catch up on mail since the earlier load-data-since date, per linked account", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdFanOut, e.HouseholdID)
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
			params[i] = river.InsertManyParams{Args: ExtendHistoryArgs{ScopedArgs: jobs.Scoped(t.Scope), AccountID: t.ID}}
		}
		_, err = h.ins.InsertManyTx(ctx, tx, params)
		return err
	})
}

// MailDocument is a PDF attachment handed to the documents module.
type MailDocument struct {
	EmailID      uuid.UUID
	AttachmentID uuid.UUID
	Filename     string
	Data         []byte
}

// DocumentSink stores a PDF attachment as a document of the mailbox owner. The integrator adapts
// documents.Service.Upload (source gmail, visibility private, deduplicated by content); the
// document stays private until its owner shares it in Documents.
type DocumentSink interface {
	UploadFromMail(ctx context.Context, s scope.Scope, d MailDocument) (uuid.UUID, error)
}

// AttachmentWorker hands one PDF attachment to the DocumentSink. It re-reads the attachment from
// the stored .eml, so job args carry ids only.
type AttachmentWorker struct {
	river.WorkerDefaults[AttachmentArgs]
	db     DB
	blobs  Blobs
	sink   DocumentSink
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *AttachmentWorker) Timeout(*river.Job[AttachmentArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *AttachmentWorker) Work(ctx context.Context, job *river.Job[AttachmentArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	var att Attachment
	var key *uuid.UUID
	err = w.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		if att, err = getAttachment(ctx, tx, job.Args.AttachmentID); err != nil {
			return err
		}
		e, err := getEmail(ctx, tx, att.EmailID, false)
		key = e.RawBlobKey
		return err
	})
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("attachment not found", err))
	}
	if err != nil {
		return err
	}
	if att.DocumentID != nil || key == nil {
		return nil
	}
	body, _, err := w.blobs.Get(ctx, *key)
	if err != nil {
		return jobs.Safe("mail: read raw message", err)
	}
	raw, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil {
		return jobs.Safe("mail: read raw message", err)
	}
	p, err := parseMessage(raw)
	if err != nil {
		return river.JobCancel(jobs.Safe("mail: message not parsable", err))
	}
	var part *parsedAttachment
	if att.MessagePath != "" {
		// A PDF inside an attached message (§9.85): the document keeps the mail's privacy.
		if a, ok := innerAttachment(expandNested(p), att.MessagePath, att.PartIndex); ok {
			part = &a
		}
	}
	for i := range p.Attachments {
		if att.MessagePath == "" && p.Attachments[i].Index == att.PartIndex {
			part = &p.Attachments[i]
		}
	}
	if part == nil || !isPDF(*part) {
		return river.JobCancel(jobs.Safe("mail: attachment is not a PDF", fmt.Errorf("part %d", att.PartIndex)))
	}
	docID, err := w.sink.UploadFromMail(ctx, s, MailDocument{EmailID: att.EmailID, AttachmentID: att.ID,
		Filename: part.Filename, Data: part.Data})
	if err != nil {
		return jobs.Safe("mail: attachment to documents failed", err)
	}
	return w.db.InScope(ctx, s, func(tx pgx.Tx) error { return setAttachmentDocument(ctx, tx, att.ID, docID) })
}
