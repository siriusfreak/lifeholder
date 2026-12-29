package documents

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

// Chunker makes extracted documents searchable. It reads the row in the caller's (owner's) scope;
// chunks inherit the document's owner, household and visibility.
type Chunker struct{}

var _ index.Chunker = Chunker{}

// SubjectKind implements index.Chunker.
func (Chunker) SubjectKind() string { return SubjectKind }

// Chunks implements index.Chunker. A document without an extraction has no text yet and yields
// no chunks; the search module indexes it again on document.extracted.
func (Chunker) Chunks(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]index.Chunk, error) {
	var owner, household uuid.UUID
	var vis, title string
	var docType, fullText, summary, lang, date *string
	var created time.Time
	err := tx.QueryRow(ctx, `SELECT owner_id, household_id, visibility, title, doc_type,
			extracted->>'full_text', extracted->>'summary', extracted->>'language', extracted->>'date', created_at
		FROM documents WHERE id = $1 AND status NOT IN ('split', 'merged')`, id).
		Scan(&owner, &household, &vis, &title, &docType, &fullText, &summary, &lang, &date, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	text := deref(fullText)
	if strings.TrimSpace(text) == "" {
		text = deref(summary)
	}
	parts := index.Split(text, index.DefaultSplit)
	if len(parts) == 0 {
		return nil, nil
	}
	occurred := created
	if date != nil {
		if t, err := time.Parse(time.DateOnly, *date); err == nil {
			occurred = t
		}
	}
	header := strings.Join(nonEmpty("Document: "+title, deref(docType), deref(date)), " | ")
	language := deref(lang)
	switch language {
	case index.LangDE, index.LangRU, index.LangEN:
	default:
		language = index.GuessLang(text)
	}
	out := make([]index.Chunk, len(parts))
	for i, p := range parts {
		out[i] = index.Chunk{
			SubjectKind: SubjectKind, SubjectID: id, Ordinal: i,
			OwnerID: owner, HouseholdID: household, Visibility: scope.Visibility(vis),
			Lang: language, Header: header, Content: p, OccurredAt: occurred,
		}
	}
	return out, nil
}

// Resolver turns document ids into citations for the viewer. Hidden ids are left out by RLS.
type Resolver struct{}

var _ refs.Resolver = Resolver{}

// SubjectKind implements refs.Resolver.
func (Resolver) SubjectKind() string { return SubjectKind }

// Resolve implements refs.Resolver.
func (Resolver) Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]refs.Ref, error) {
	// The title is the document's Label, as lists name it, not the raw title (often the file name).
	rows, err := tx.Query(ctx, `SELECT id, title, filename, merchant, extracted->>'title', visibility
		FROM documents WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refs.Ref
	for rows.Next() {
		var r refs.Ref
		var d Document
		var vis string
		if err := rows.Scan(&r.ID, &d.Title, &d.Filename, &d.Issuer, &d.ExtractedTitle, &vis); err != nil {
			return nil, err
		}
		r.Title = d.Label()
		r.Kind, r.Visibility, r.URL = SubjectKind, scope.Visibility(vis), "/documents/"+r.ID.String()
		out = append(out, r)
	}
	return out, rows.Err()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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
