package mail

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// storeAttachments stores a parsed mail's attachment rows, the messages inside it (email_parts)
// and their own attachments (message_path = the inner message's path), and queues the PDF hand-over
// to documents for every PDF on any level that has no document yet (§9.85). Idempotent: rows are
// upserted by (email_id, message_path, part_index) and (email_id, path).
func storeAttachments(ctx context.Context, tx pgx.Tx, ins Inserter, s scope.Scope, emailID uuid.UUID, p parsedMessage, hasBlob bool) error {
	queuePDF := func(path string, a parsedAttachment) error {
		aid, err := insertAttachment(ctx, tx, s, emailID, path, a)
		if err != nil {
			return err
		}
		if !isPDF(a) || !hasBlob {
			return nil
		}
		var done bool
		if err := tx.QueryRow(ctx, `SELECT document_id IS NOT NULL FROM email_attachments WHERE id = $1`, aid).Scan(&done); err != nil {
			return err
		}
		if done {
			return nil
		}
		_, err = ins.InsertTx(ctx, tx, AttachmentArgs{ScopedArgs: jobs.Scoped(s), AttachmentID: aid}, nil)
		return err
	}
	for _, a := range p.Attachments {
		if err := queuePDF("", a); err != nil {
			return err
		}
	}
	for _, m := range expandNested(p) {
		if err := upsertPart(ctx, tx, s, emailID, m); err != nil {
			return err
		}
		for _, a := range m.Attachments {
			if err := queuePDF(m.Path, a); err != nil {
				return err
			}
		}
	}
	return nil
}

// ReparseNestedArgs re-reads the owner's stored raw mails that were parsed before
// NestedParseVersion and carry attached messages or are forwards: the forward-aware body text, the
// inner messages, their PDFs (to documents), a fresh workday scan of those mails and, where the
// classifier saw nothing but the forward, a new classification. Ids only (§9.2).
type ReparseNestedArgs struct {
	jobs.ScopedArgs
	// Round numbers the follow-up runs of one pass. A full batch queues the next run while this one
	// is still running; with the same args River's uniqueness (running included) would drop it, so
	// each follow-up carries the next round.
	Round int `json:"round,omitempty"`
}

// Kind implements river.JobArgs.
func (ReparseNestedArgs) Kind() string { return "mail.reparse_nested" }

// InsertOpts implements river.JobArgsWithInsertOpts: reads blobs, no LLM; one per owner while
// unfinished (running included, so a second request does not run beside the first).
func (ReparseNestedArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// reparseBatch bounds the mails one run re-reads (raw mails can be tens of MB); a full batch queues
// the next run.
const reparseBatch = 40

// reparseCandidates: not yet parsed with this version, a stored raw mail, and an attachment that may
// be a message (by type, name or the octet-stream label .eml often gets) or a forward subject.
const reparseCandidates = `SELECT e.id, e.raw_blob_key FROM emails e
	WHERE e.owner_id = lh_user_id() AND e.nested_version < $1 AND e.raw_blob_key IS NOT NULL
	  AND (e.subject ~* $2 OR e.body_text ~* $3 OR EXISTS (SELECT 1 FROM email_attachments a WHERE a.email_id = e.id
	      AND a.message_path = '' AND (a.mime_type IN ('message/rfc822', 'message/global', 'application/vnd.ms-outlook',
	        'application/octet-stream', 'text/plain') OR a.filename ~* '\.(eml|msg)$')))
	ORDER BY e.internal_at, e.id LIMIT $4`

// Reparser runs the retro job.
type Reparser struct {
	db     DB
	blobs  Blobs
	jobs   Inserter
	pub    events.Publisher
	logger *slog.Logger
}

// ReparseStats reports one run.
type ReparseStats struct {
	Mails        int  `json:"mails"`
	Parts        int  `json:"parts"`
	BodyChanged  int  `json:"body_changed"`
	Reclassified int  `json:"reclassified"`
	More         bool `json:"more"`
}

// Reparse re-reads the next batch of the caller's own candidate mails.
func (r *Reparser) Reparse(ctx context.Context, s scope.Scope) (ReparseStats, error) {
	return r.ReparseRound(ctx, s, 0)
}

// ReparseRound is Reparse as round round of a pass; a full batch queues round+1.
func (r *Reparser) ReparseRound(ctx context.Context, s scope.Scope, round int) (ReparseStats, error) {
	type cand struct {
		id  uuid.UUID
		key uuid.UUID
	}
	var cands []cand
	err := r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, reparseCandidates, NestedParseVersion, workdayForward, forwardOnlyMarker.String(), reparseBatch)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var c cand
			if err := rows.Scan(&c.id, &c.key); err != nil {
				return err
			}
			cands = append(cands, c)
		}
		return rows.Err()
	})
	if err != nil {
		return ReparseStats{}, err
	}
	var st ReparseStats
	rescan := false
	for _, c := range cands {
		p, ok, err := r.read(ctx, c.key)
		if err != nil {
			return st, err
		}
		err = r.db.InScope(ctx, s, func(tx pgx.Tx) error {
			if !ok { // gone or unparsable: mark it read, nothing else to do
				_, err := tx.Exec(ctx, `UPDATE emails SET nested_version = $2 WHERE id = $1 AND owner_id = lh_user_id()`, c.id, NestedParseVersion)
				return err
			}
			res, err := r.apply(ctx, tx, s, c.id, p)
			if err != nil {
				return err
			}
			st.Mails++
			st.Parts += res.parts
			if res.bodyChanged {
				st.BodyChanged++
			}
			if res.reclassify {
				st.Reclassified++
			}
			rescan = rescan || res.parts > 0 || res.bodyChanged
			return nil
		})
		if err != nil {
			return st, err
		}
	}
	st.More = len(cands) == reparseBatch
	return st, r.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if rescan {
			if _, err := r.jobs.InsertTx(ctx, tx, WorkdayScanArgs{ScopedArgs: jobs.Scoped(s)}, nil); err != nil {
				return err
			}
		}
		if st.More {
			_, err := r.jobs.InsertTx(ctx, tx, ReparseNestedArgs{ScopedArgs: jobs.Scoped(s), Round: round + 1}, &river.InsertOpts{ScheduledAt: time.Now().Add(5 * time.Second)})
			return err
		}
		return nil
	})
}

// read loads and parses one raw mail; ok is false when the blob is gone or the mail unparsable.
func (r *Reparser) read(ctx context.Context, key uuid.UUID) (parsedMessage, bool, error) {
	body, _, err := r.blobs.Get(ctx, key)
	if err != nil {
		r.logger.WarnContext(ctx, "mail: reparse skipped a raw mail", "blob_key", key, "error_class", errClass(err))
		return parsedMessage{}, false, nil
	}
	raw, err := io.ReadAll(body)
	_ = body.Close()
	if err != nil {
		return parsedMessage{}, false, jobs.Safe("mail: read raw message", err)
	}
	p, err := parseMessage(raw)
	if err != nil {
		return parsedMessage{}, false, nil
	}
	return p, true, nil
}

type reparseResult struct {
	parts       int
	bodyChanged bool
	reclassify  bool
}

// apply stores one re-read mail: body, attachments, inner messages; drops the mail's workday
// signals (the scan reads it again, now with its inner messages); resets a classification the model
// made from an empty forward; publishes mail.email_updated so search re-indexes it.
func (r *Reparser) apply(ctx context.Context, tx pgx.Tx, s scope.Scope, id uuid.UUID, p parsedMessage) (reparseResult, error) {
	var res reparseResult
	var oldBody string
	var kind, by *string
	if err := tx.QueryRow(ctx, `SELECT body_text, kind, classified_by FROM emails WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id).
		Scan(&oldBody, &kind, &by); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return res, nil
		}
		return res, err
	}
	if p.Text != oldBody {
		res.bodyChanged = true
		if _, err := tx.Exec(ctx, `UPDATE emails SET body_text = $2, snippet = $3 WHERE id = $1`, id, p.Text, snippetOf(p.Text)); err != nil {
			return res, err
		}
	}
	if err := storeAttachments(ctx, tx, r.jobs, s, id, p, true); err != nil {
		return res, err
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM email_parts WHERE email_id = $1`, id).Scan(&res.parts); err != nil {
		return res, err
	}
	if res.parts > 0 || res.bodyChanged {
		if _, err := tx.Exec(ctx, `DELETE FROM mail_workday_signals WHERE email_id = $1 AND owner_id = lh_user_id()`, id); err != nil {
			return res, err
		}
		// The model classified the forward alone (empty body, no inner messages): read it again. A
		// rule's decision, or one about any other kind, stands.
		if by != nil && *by == string(ByLLM) && kind != nil && (*kind == string(KindPersonal) || *kind == string(KindOther)) {
			res.reclassify = true
			if _, err := tx.Exec(ctx, `UPDATE emails SET kind = NULL, classified_by = NULL, classified_at = NULL, extracted = NULL,
					llm_provider = NULL, llm_model = NULL WHERE id = $1`, id); err != nil {
				return res, err
			}
			if _, err := r.jobs.InsertTx(ctx, tx, ClassifyArgs{ScopedArgs: jobs.Scoped(s), EmailID: id},
				&river.InsertOpts{Queue: jobs.QueueLLMBulk}); err != nil {
				return res, err
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE emails SET nested_version = $2 WHERE id = $1`, id, NestedParseVersion); err != nil {
		return res, err
	}
	if res.parts > 0 || res.bodyChanged {
		if err := publish(ctx, r.pub, tx, KindEmailUpdated, SubjectEmail, id, s, scope.Private, "system", nil); err != nil {
			return res, err
		}
	}
	return res, nil
}

// ReparseNestedWorker runs ReparseNestedArgs.
type ReparseNestedWorker struct {
	river.WorkerDefaults[ReparseNestedArgs]
	reparser *Reparser
}

// Timeout implements river.Worker: a batch of raw mails, each up to tens of MB.
func (w *ReparseNestedWorker) Timeout(*river.Job[ReparseNestedArgs]) time.Duration {
	return 10 * time.Minute
}

// Work implements river.Worker.
func (w *ReparseNestedWorker) Work(ctx context.Context, job *river.Job[ReparseNestedArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if _, err := w.reparser.ReparseRound(ctx, s, job.Args.Round); err != nil {
		return jobs.Safe("mail: reparse of stored mail failed", err)
	}
	return nil
}

// ReparseNestedAllArgs fans the retro job out over the owners of linked accounts (on start).
type ReparseNestedAllArgs struct{}

// Kind implements river.JobArgs.
func (ReparseNestedAllArgs) Kind() string { return "mail.reparse_nested_all" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReparseNestedAllArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// ReparseNestedAllWorker queues a retro run per owner of a linked Gmail account; each run finds
// nothing once every mail carries the current NestedParseVersion.
type ReparseNestedAllWorker struct {
	river.WorkerDefaults[ReparseNestedAllArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *ReparseNestedAllWorker) Work(ctx context.Context, _ *river.Job[ReparseNestedAllArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "mail: re-read stored mail with attached messages per linked account", fanOutQuery,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ReparseNestedArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PeriodicReparseNested runs the retro job once at start (the backfill on deploy) and daily after.
func PeriodicReparseNested() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return ReparseNestedAllArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
