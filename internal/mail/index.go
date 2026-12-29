package mail

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Chunker makes the owner's emails searchable. It reads in the caller's scope, so only the
// mailbox owner's search job can produce chunks, and the chunks are always private (§9.11).
// Promotions and newsletters are indexed by subject and summary only (ingest report §4.3).
type Chunker struct{}

var _ index.Chunker = Chunker{}

// SubjectKind implements index.Chunker.
func (Chunker) SubjectKind() string { return SubjectEmail }

// Chunks implements index.Chunker.
func (Chunker) Chunks(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]index.Chunk, error) {
	var owner, household uuid.UUID
	var from, fromName, subject, body string
	var kind, summary *string
	var at time.Time
	err := tx.QueryRow(ctx, `SELECT owner_id, household_id, from_addr, from_name, subject, body_text, kind,
			extracted->>'summary', internal_at
		FROM emails WHERE id = $1 AND owner_id = lh_user_id()`, id).
		Scan(&owner, &household, &from, &fromName, &subject, &body, &kind, &summary, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inner, err := listParts(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	text := withParts(body, inner)
	if k := deref(kind); k == string(KindNewsletter) || k == string(KindOffer) || k == string(KindDiscount) {
		text = strings.TrimSpace(subject + "\n" + deref(summary))
	}
	parts := index.Split(text, index.DefaultSplit)
	if len(parts) == 0 {
		parts = []string{subject}
	}
	if strings.TrimSpace(parts[0]) == "" {
		return nil, nil
	}
	header := strings.Join(nonEmpty("Email from: "+strings.TrimSpace(fromName+" <"+from+">"), "Subject: "+subject,
		at.Format(time.DateOnly), deref(kind)), " | ")
	lang := index.GuessLang(text)
	out := make([]index.Chunk, len(parts))
	for i, p := range parts {
		out[i] = index.Chunk{SubjectKind: SubjectEmail, SubjectID: id, Ordinal: i,
			OwnerID: owner, HouseholdID: household, Visibility: scope.Private,
			Lang: lang, Header: header, Content: p, OccurredAt: at}
	}
	return out, nil
}

func nonEmpty(ss ...string) []string {
	out := ss[:0]
	for _, s := range ss {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// EmailResolver turns email ids into citations. Only the owner sees them (RLS); for anyone else
// the ids are absent, so a citation never reveals that a private email exists.
type EmailResolver struct{}

var _ refs.Resolver = EmailResolver{}

// SubjectKind implements refs.Resolver.
func (EmailResolver) SubjectKind() string { return SubjectEmail }

// Resolve implements refs.Resolver.
func (EmailResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, subject, from_name, from_addr FROM emails WHERE id = ANY($1) AND owner_id = lh_user_id()`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var subject, name, addr string
		if err := rows.Scan(&r.ID, &subject, &name, &addr); err != nil {
			return nil, err
		}
		from := name
		if from == "" {
			from = addr
		}
		r.Kind, r.Visibility, r.URL = SubjectEmail, scope.Private, "/inbox/all?email="+r.ID.String()
		r.Title = strings.TrimSpace(from + " · " + subject)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ExtractionResolver turns extraction ids into citations. A shared receipt resolves for the
// spouse too, titled by its facts only; its source email is not part of the ref.
type ExtractionResolver struct{}

var _ refs.Resolver = ExtractionResolver{}

// SubjectKind implements refs.Resolver.
func (ExtractionResolver) SubjectKind() string { return SubjectExtraction }

// Resolve implements refs.Resolver.
func (ExtractionResolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, merchant, COALESCE(total::text || ' ' || currency, ''), visibility
		FROM mail_extractions WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var kind, merchant, total, vis string
		if err := rows.Scan(&r.ID, &kind, &merchant, &total, &vis); err != nil {
			return nil, err
		}
		r.Kind, r.Visibility = SubjectExtraction, scope.Visibility(vis)
		r.Title = strings.Join(nonEmpty(merchant, total), " · ")
		r.URL = "/inbox/" + tabOf(ExtractionKind(kind)) + "?extraction=" + r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

// tabOf is the inbox tab listing an extraction kind.
func tabOf(k ExtractionKind) string {
	switch k {
	case ExtractReceipt:
		return "receipts"
	case ExtractOrder:
		return "orders"
	case ExtractOffer:
		return "offers"
	default:
		return "invoices"
	}
}
