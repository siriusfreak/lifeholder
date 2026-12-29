package documents

import (
	"context"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The GiroCode backfill (§9.51): documents extracted before the decoder existed are looked at
// once, a bounded batch per member per run (on start and every two hours), newest first. No LLM is
// involved; a document is marked as looked at either way and never scanned again by the backfill,
// unless no parse worker could be started (that is no answer about it: it stays unchecked).

// epcBatch bounds the documents one member's run looks at.
const epcBatch = 40

// EPCArgs scans a batch of one member's documents. Ids only.
type EPCArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (EPCArgs) Kind() string { return "documents.epc" }

// InsertOpts implements river.JobArgsWithInsertOpts: background work, once per member and hour.
func (EPCArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, Priority: 4, MaxAttempts: 2,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// EPCWorker runs EPCArgs.
type EPCWorker struct {
	river.WorkerDefaults[EPCArgs]
	db        DB
	blobs     Blobs
	publisher events.Publisher
	logger    *slog.Logger
}

// NewEPCWorker builds the worker (tests).
func NewEPCWorker(db DB, blobs Blobs, pub events.Publisher, logger *slog.Logger) *EPCWorker {
	return &EPCWorker{db: db, blobs: blobs, publisher: pub, logger: logger}
}

// Timeout implements river.Worker.
func (w *EPCWorker) Timeout(*river.Job[EPCArgs]) time.Duration { return 10 * time.Minute }

// Work implements river.Worker.
func (w *EPCWorker) Work(ctx context.Context, job *river.Job[EPCArgs]) error {
	_, err := w.scan(ctx, job.Args.Scope(), epcBatch)
	return err
}

// scan looks at up to limit unchecked documents of the member; found counts GiroCodes.
func (w *EPCWorker) scan(ctx context.Context, sc scope.Scope, limit int) (found int, err error) {
	var docs []Document
	err = w.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+summaryColumns+` FROM documents
			WHERE owner_id = lh_user_id() AND status = 'extracted' AND epc_checked_at IS NULL
			ORDER BY created_at DESC, id LIMIT $1`, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDocument(rows, false)
			if err != nil {
				return err
			}
			docs = append(docs, d)
		}
		return rows.Err()
	})
	if err != nil {
		return 0, jobs.Safe("list documents for GiroCode", err)
	}
	for _, d := range docs {
		if err := ctx.Err(); err != nil {
			return found, err
		}
		var js []byte
		if epcCarrier(d.MIMEType) && d.Source != SourceBroker {
			data, err := readAll(ctx, w.blobs, d.BlobKey)
			if err != nil {
				w.logger.WarnContext(ctx, "documents: GiroCode backfill could not read a file", "document_id", d.ID)
			} else {
				var unchecked bool
				if js, unchecked = findEPC(ctx, w.logger, d, data); unchecked {
					// No parse worker could be started: no answer about this document or the
					// next ones. They stay unchecked; the job tries again later.
					return found, jobs.Safe("GiroCode search", parsebox.ErrUnavailable)
				}
			}
		}
		if js != nil {
			found++
		}
		err := w.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE documents SET epc = $2, epc_checked_at = now()
				WHERE id = $1 AND blob_key = $3 AND epc_checked_at IS NULL`, d.ID, js, d.BlobKey)
			if err != nil || tag.RowsAffected() == 0 || js == nil {
				return err
			}
			return publishSystem(ctx, w.publisher, tx, d, KindUpdated)
		})
		if err != nil {
			return found, jobs.Safe("store GiroCode", err)
		}
	}
	if len(docs) > 0 {
		w.logger.InfoContext(ctx, "documents: GiroCode backfill", "checked", len(docs), "found", found)
	}
	return found, nil
}

// EPCPeriodicArgs fans the backfill out to the members who still have unchecked documents.
type EPCPeriodicArgs struct{}

// Kind implements river.JobArgs.
func (EPCPeriodicArgs) Kind() string { return "documents.epc_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (EPCPeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// EPCPeriodicWorker runs EPCPeriodicArgs (system path: ids, status and the checked mark only).
type EPCPeriodicWorker struct {
	river.WorkerDefaults[EPCPeriodicArgs]
	kit *paperKit
}

// Timeout implements river.Worker.
func (w *EPCPeriodicWorker) Timeout(*river.Job[EPCPeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *EPCPeriodicWorker) Work(ctx context.Context, _ *river.Job[EPCPeriodicArgs]) error {
	if w.kit == nil || w.kit.system == nil || w.kit.many == nil {
		return nil
	}
	_, err := jobs.FanOut(ctx, w.kit.system, w.kit.many, "documents: GiroCode backfill per member",
		`SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM documents
		 WHERE epc_checked_at IS NULL AND status = 'extracted' ORDER BY owner_id, id`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return EPCArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// every is a fixed-interval schedule.
type every time.Duration

// Next implements river.PeriodicSchedule.
func (e every) Next(t time.Time) time.Time { return t.Add(time.Duration(e)) }

func epcPeriodic() *river.PeriodicJob {
	return river.NewPeriodicJob(every(2*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return EPCPeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

func readLimited(r io.Reader, n int64) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, n+1))
}
