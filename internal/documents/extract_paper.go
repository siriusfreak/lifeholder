package documents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// KindNeedsPassword is published when a locked PDF waits for its owner's password (§9.49).
const KindNeedsPassword = "document.needs_password"

// passwordTaskKey is the dedupe key of the «enter the password» to-do. It is no follow.doc key:
// the to-do stays private (the password is the owner's) even when the document is shared.
func passwordTaskKey(id uuid.UUID) string { return "documents.pdf_password:" + id.String() }

// unlock opens a locked PDF with the owner's stored passwords. It returns the decrypted bytes
// (and makes them the working file, keeping the locked one as the original), or locked=true after
// marking the document needs_password with a to-do for its owner. An unreadable PDF is handed
// on as it is (the LLM may still read it).
func (w *ExtractWorker) unlock(ctx context.Context, sc scope.Scope, doc Document, data []byte, locale string) ([]byte, bool, error) {
	var cands []candidate
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		cands, err = w.paper.passwordCandidates(ctx, tx, doc.OwnerID, w.paper.senderHint(ctx, tx, doc))
		return err
	})
	if err != nil {
		return nil, false, jobs.Safe("load pdf passwords", err)
	}
	pws := make([]string, len(cands))
	for i, c := range cands {
		pws[i] = c.password
	}
	out, used, err := parsebox.Decrypt(ctx, data, pws)
	switch {
	case errors.Is(err, pdfops.ErrNeedsPassword):
		return nil, true, w.markLocked(ctx, sc, doc, locale)
	case err != nil:
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		w.logger.WarnContext(ctx, "documents: encrypted pdf not readable; extracting as it is", "document_id", doc.ID)
		return data, false, nil
	}
	var usedID *uuid.UUID
	if used >= 0 {
		usedID = &cands[used].id
	}
	if err := w.keepDecrypted(ctx, doc, out, usedID); err != nil {
		return nil, false, err
	}
	if err := w.paper.closeTask(ctx, sc, passwordTaskKey(doc.ID)); err != nil {
		w.logger.WarnContext(ctx, "documents: password to-do not closed", "document_id", doc.ID, "error", err)
	}
	w.logger.InfoContext(ctx, "documents: locked pdf opened", "document_id", doc.ID, "stored_password", used >= 0)
	return out, false, nil
}

// keepDecrypted stores the decrypted file as the working file; the locked file stays as the
// original (its hash still deduplicates a re-delivery).
func (w *ExtractWorker) keepDecrypted(ctx context.Context, doc Document, plain []byte, usedID *uuid.UUID) error {
	obj, err := w.blobs.Put(ctx, bytes.NewReader(plain), "application/pdf")
	if err != nil {
		return jobs.Safe("store decrypted pdf", err)
	}
	sum := sha256.Sum256(plain)
	replaced := false
	err = jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var dup bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM documents WHERE owner_id = $1 AND sha256 = $2 AND id <> $3)`,
			doc.OwnerID, sum[:], doc.ID).Scan(&dup); err != nil {
			return err
		}
		if !dup {
			tag, err := tx.Exec(ctx, `UPDATE documents SET blob_key = $2, sha256 = $3, size_bytes = $4,
					original_blob_key = blob_key, original_sha256 = sha256, original_size = size_bytes, pdf_unlocked = $5
				WHERE id = $1 AND blob_key = $6 AND original_blob_key IS NULL`,
				doc.ID, obj.Key, sum[:], int64(len(plain)), usedID != nil, doc.BlobKey)
			if err != nil {
				return err
			}
			replaced = tag.RowsAffected() == 1
		}
		if usedID != nil {
			if _, err := tx.Exec(ctx, `UPDATE document_pdf_passwords SET used_count = used_count + 1, last_used_at = now()
				WHERE id = $1 AND owner_id = lh_user_id()`, *usedID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || !replaced {
		// Not replaced (the same plain file is another document, or it was replaced already): the
		// decrypted bytes are still used for this extraction.
		if derr := w.blobs.Delete(context.WithoutCancel(ctx), obj.Key); derr != nil {
			w.logger.WarnContext(ctx, "documents: orphan blob not deleted", "blob_key", obj.Key, "error", derr)
		}
	}
	if err != nil {
		return jobs.Safe("store decrypted pdf", err)
	}
	return nil
}

// markLocked sets needs_password, announces it and asks the owner for the password.
func (w *ExtractWorker) markLocked(ctx context.Context, sc scope.Scope, doc Document, locale string) error {
	var title string
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		cur, err := getDocument(ctx, tx, doc.ID, false, true)
		if err != nil {
			return err
		}
		title = cur.Label()
		if err := setStatus(ctx, tx, doc.ID, StatusNeedsPassword); err != nil {
			return err
		}
		return w.publisher.Publish(ctx, tx, events.Event{Kind: KindNeedsPassword, SubjectKind: SubjectKind, SubjectID: doc.ID,
			OwnerID: cur.OwnerID, HouseholdID: cur.HouseholdID, Visibility: scope.Private, Origin: "system"})
	})
	if err != nil {
		return jobs.Safe("mark pdf locked", err)
	}
	t := tasksport.NewTask{Title: passwordTaskTitle(locale, title), Notes: passwordTaskNotes(locale),
		SourceKind: SubjectKind, SourceID: doc.ID, DedupeKey: passwordTaskKey(doc.ID), Visibility: scope.Private}
	if err := w.paper.createTask(ctx, sc, t); err != nil {
		w.logger.WarnContext(ctx, "documents: password to-do not created", "document_id", doc.ID, "error", err)
	}
	w.logger.InfoContext(ctx, "documents: pdf needs a password", "document_id", doc.ID)
	return nil
}

func passwordTaskTitle(locale, title string) string {
	title = truncate(title, 120)
	if locale == "ru" {
		return "Введите пароль к PDF «" + title + "»"
	}
	return "Enter the password for the PDF «" + title + "»"
}

func passwordTaskNotes(locale string) string {
	if locale == "ru" {
		return "Файл защищён паролем (часто дата рождения или табельный номер). Добавьте пароль в Настройки → Пароли PDF — " +
			"документ будет распознан заново."
	}
	return "The file is password-protected (often a birth date or personnel number). Add the password under " +
		"Settings → PDF passwords and the document is read again."
}

// epcTimeout bounds the GiroCode search of one document, counted from when a parse worker is
// free: a search that only waited behind other parses is no answer about the document (and an
// answer, even «none», is stored for good).
const epcTimeout = 45 * time.Second

// findEPC looks for a GiroCode on the document (§9.51). Anything wrong is logged without content
// and yields nil: the extraction never fails because of it. unchecked is set when no parse worker
// could be started: that is no answer about the document, so the caller leaves it unchecked (the
// backfill looks again) instead of storing «none» for good.
func (w *ExtractWorker) findEPC(ctx context.Context, doc Document, data []byte) (js []byte, unchecked bool) {
	return findEPC(ctx, w.logger, doc, data)
}

// epcCarriers are the files a GiroCode can be read from.
func epcCarrier(mime string) bool {
	return mime == "application/pdf" || mime == "image/jpeg" || mime == "image/png" || mime == "image/gif"
}

func findEPC(ctx context.Context, logger interface {
	WarnContext(context.Context, string, ...any)
	InfoContext(context.Context, string, ...any)
}, doc Document, data []byte) (js []byte, unchecked bool) {
	if !epcCarrier(doc.MIMEType) || doc.Source == SourceBroker {
		return nil, false
	}
	f, err := parsebox.FindGiroCode(parsebox.WithRunTimeout(ctx, epcTimeout), doc.MIMEType, data)
	switch {
	case errors.Is(err, girocode.ErrInvalid):
		logger.InfoContext(ctx, "documents: invalid GiroCode ignored", "document_id", doc.ID)
		return nil, false
	case errors.Is(err, parsebox.ErrUnavailable):
		logger.WarnContext(ctx, "documents: GiroCode search postponed: no parse worker", "document_id", doc.ID)
		return nil, true
	case err != nil:
		if !errors.Is(err, pdfops.ErrUnreadable) && !errors.Is(err, pdfops.ErrNeedsPassword) {
			logger.WarnContext(ctx, "documents: GiroCode search failed", "document_id", doc.ID, "reason", errReason(err))
		}
		return nil, false
	case f == nil:
		return nil, false
	}
	js, err = json.Marshal(f)
	if err != nil {
		return nil, false
	}
	logger.InfoContext(ctx, "documents: GiroCode found", "document_id", doc.ID, "source", string(f.Source))
	return js, false
}

// errReason is a short, content-free reason for logs.
func errReason(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, pdfops.ErrTooLarge):
		return "too_large"
	case errors.Is(err, pdfops.ErrPages):
		return "pages"
	}
	return strings.SplitN(err.Error(), ":", 2)[0]
}
