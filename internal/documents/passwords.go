package documents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Passwords for locked PDFs (§9.49): payslip portals, Krankenkassen, insurers and telecoms send
// PDFs locked with a birth date or a personnel number. A member stores them here; they are always
// private (CHECK in the table), sealed with the server key, never returned by the API, and only
// ever tried on that member's own documents.

// PDFPassword is a stored password as the API shows it: never the secret.
type PDFPassword struct {
	ID          uuid.UUID
	Label       string
	SenderMatch *string
	UsedCount   int
	LastUsedAt  *time.Time
	CreatedAt   time.Time
}

// NewPDFPassword is what a member adds.
type NewPDFPassword struct {
	Label string
	// SenderMatch narrows which documents it is tried on first: part of the mail sender's
	// address or name, or of the file name ("" = any).
	SenderMatch string
	Password    string
}

// Limits of stored passwords.
const (
	MaxPDFPasswords     = 50
	maxPasswordRunes    = 128
	maxPasswordLabel    = 100
	maxSenderMatchRunes = 200
	// maxRetried bounds the locked documents queued again when a password is added.
	maxRetried = 200
)

// ErrNoSealer: the server has no sealing key, so no password can be stored.
var ErrNoSealer = errors.New("documents: password storage is not configured")

// pdfPasswordPurpose is the sealing purpose (associated data).
const pdfPasswordPurpose = "pdf_password"

func passwordAD(id, owner uuid.UUID) crypto.AD {
	return crypto.AD{Table: "document_pdf_passwords", RowID: id.String(), OwnerID: owner, Purpose: pdfPasswordPurpose}
}

// PDFPasswords lists the caller's stored passwords.
func (s *Service) PDFPasswords(ctx context.Context, sc scope.Scope) ([]PDFPassword, error) {
	var out []PDFPassword
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, label, sender_match, used_count, last_used_at, created_at
			FROM document_pdf_passwords WHERE owner_id = lh_user_id() ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PDFPassword, error) {
			var p PDFPassword
			err := r.Scan(&p.ID, &p.Label, &p.SenderMatch, &p.UsedCount, &p.LastUsedAt, &p.CreatedAt)
			return p, err
		})
		return err
	})
	if out == nil {
		out = []PDFPassword{}
	}
	return out, err
}

// AddPDFPassword stores a password and queues the caller's locked documents for another try.
// retried is how many were queued.
func (s *Service) AddPDFPassword(ctx context.Context, sc scope.Scope, in NewPDFPassword) (PDFPassword, int, error) {
	if s.paper == nil || s.paper.sealer == nil {
		return PDFPassword{}, 0, ErrNoSealer
	}
	label := strings.Join(strings.Fields(in.Label), " ")
	match := strings.TrimSpace(in.SenderMatch)
	switch {
	case in.Password == "" || utf8.RuneCountInString(in.Password) > maxPasswordRunes || !utf8.ValidString(in.Password):
		return PDFPassword{}, 0, fmt.Errorf("%w: password must be 1..%d characters", ErrInvalid, maxPasswordRunes)
	case label == "" || utf8.RuneCountInString(label) > maxPasswordLabel:
		return PDFPassword{}, 0, fmt.Errorf("%w: label must be 1..%d characters", ErrInvalid, maxPasswordLabel)
	case match != "" && (utf8.RuneCountInString(match) < 2 || utf8.RuneCountInString(match) > maxSenderMatchRunes):
		return PDFPassword{}, 0, fmt.Errorf("%w: sender match must be 2..%d characters", ErrInvalid, maxSenderMatchRunes)
	}
	id := uuid.New()
	sealed, err := s.paper.sealer.Seal([]byte(in.Password), passwordAD(id, sc.UserID))
	if err != nil {
		return PDFPassword{}, 0, fmt.Errorf("documents: seal password: %w", err)
	}
	var out PDFPassword
	retried := 0
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM document_pdf_passwords WHERE owner_id = lh_user_id()`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxPDFPasswords {
			return fmt.Errorf("%w: at most %d passwords", ErrInvalid, MaxPDFPasswords)
		}
		var m *string
		if match != "" {
			m = &match
		}
		if err := tx.QueryRow(ctx, `INSERT INTO document_pdf_passwords (id, owner_id, household_id, label, sender_match, secret)
				VALUES ($1, $2, $3, $4, $5, $6) RETURNING id, label, sender_match, used_count, last_used_at, created_at`,
			id, sc.UserID, sc.HouseholdID, label, m, sealed).
			Scan(&out.ID, &out.Label, &out.SenderMatch, &out.UsedCount, &out.LastUsedAt, &out.CreatedAt); err != nil {
			return err
		}
		var err error
		retried, err = s.retryLocked(ctx, tx, sc)
		return err
	})
	return out, retried, err
}

// retryLocked queues the caller's documents waiting for a password for another extraction.
func (s *Service) retryLocked(ctx context.Context, tx pgx.Tx, sc scope.Scope) (int, error) {
	rows, err := tx.Query(ctx, `UPDATE documents SET status = 'uploaded'
		WHERE id IN (SELECT id FROM documents WHERE owner_id = lh_user_id() AND status = 'needs_password'
		             ORDER BY created_at DESC LIMIT $1)
		RETURNING id`, maxRetried)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if _, err := s.jobs.InsertTx(ctx, tx, reextractArgs(sc, id), nil); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// DeletePDFPassword removes one of the caller's passwords.
func (s *Service) DeletePDFPassword(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM document_pdf_passwords WHERE id = $1 AND owner_id = lh_user_id()`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// candidate is an opened password with its row id.
type candidate struct {
	id       uuid.UUID
	password string
}

// passwordCandidates opens the owner's passwords, those whose sender match fits hint first. It
// reads only the job owner's own rows (explicitly, besides RLS): a spouse's password is never
// tried on the other's documents. A value that does not open (rotated away key) is skipped.
func (k *paperKit) passwordCandidates(ctx context.Context, tx pgx.Tx, owner uuid.UUID, hint string) ([]candidate, error) {
	if k == nil || k.sealer == nil {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(sender_match, ''), secret FROM document_pdf_passwords
		WHERE owner_id = $1 AND owner_id = lh_user_id() ORDER BY last_used_at DESC NULLS LAST, created_at`, owner)
	if err != nil {
		return nil, err
	}
	type row struct {
		id            uuid.UUID
		match, secret string
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		err := r.Scan(&x.id, &x.match, &x.secret)
		return x, err
	})
	if err != nil {
		return nil, err
	}
	hint = strings.ToLower(hint)
	matches := func(x row) bool {
		return x.match != "" && hint != "" && strings.Contains(hint, strings.ToLower(x.match))
	}
	slices.SortStableFunc(all, func(a, b row) int {
		switch ma, mb := matches(a), matches(b); {
		case ma && !mb:
			return -1
		case mb && !ma:
			return 1
		}
		return 0
	})
	out := make([]candidate, 0, len(all))
	for _, x := range all {
		pt, err := k.sealer.Open(x.secret, passwordAD(x.id, owner))
		if err != nil {
			continue
		}
		out = append(out, candidate{id: x.id, password: string(pt)})
	}
	return out, nil
}

// senderHint is what passwords are matched against: the mail sender, else the file name.
func (k *paperKit) senderHint(ctx context.Context, tx pgx.Tx, d Document) string {
	hint := d.Filename
	if k == nil {
		return hint
	}
	var sourceRef *string
	if err := tx.QueryRow(ctx, `SELECT source_ref FROM documents WHERE id = $1`, d.ID).Scan(&sourceRef); err != nil {
		return hint
	}
	rd := RelatedDoc{ID: d.ID, OwnerID: d.OwnerID, Source: d.Source}
	if sourceRef != nil {
		rd.SourceRef = *sourceRef
	}
	for _, src := range k.senders {
		// A savepoint: a failing lookup must not abort the extraction's transaction.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return hint
		}
		from, err := src.Sender(ctx, sp, rd)
		if err != nil {
			_ = sp.Rollback(ctx)
			continue
		}
		_ = sp.Commit(ctx)
		if from != "" {
			return from + " " + hint
		}
	}
	return hint
}
