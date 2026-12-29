package server

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// utilityLetters is utilities.Letters over the documents table, in the caller's scope (RLS decides what is
// read): the energy-letter pass (§9.71) reads the extraction's transcription, title, issuer, date and type.
type utilityLetters struct{ db scopedDB }

const letterDocColumns = `id, owner_id, visibility, COALESCE(NULLIF(btrim(extracted->>'title'), ''), title),
	COALESCE(extracted->'issuer'->>'name', ''), doc_date, COALESCE(doc_type, extracted->>'doc_type', ''),
	left(COALESCE(extracted->>'full_text', ''), $1), updated_at`

func scanLetterDoc(row pgx.Row) (utilities.LetterDoc, error) {
	var d utilities.LetterDoc
	var vis string
	err := row.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.Issuer, &d.Date, &d.DocType, &d.Text, &d.UpdatedAt)
	d.Visibility = scope.Visibility(vis)
	return d, err
}

// EnergyCandidates implements utilities.Letters: extracted documents from since on, newest first, whose
// transcription names an energy marker (utilities.EnergyMarkerSQL); copies of one document come once.
func (a utilityLetters) EnergyCandidates(ctx context.Context, s scope.Scope, since time.Time, limit int) ([]utilities.LetterDoc, error) {
	var out []utilities.LetterDoc
	err := a.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+letterDocColumns+` FROM (
				SELECT DISTINCT ON (owner_id, COALESCE(dup_key, id::text)) * FROM documents
				WHERE status = 'extracted' AND COALESCE(doc_date, created_at::date) >= $2
				  AND extracted->>'full_text' ~* $3
				ORDER BY owner_id, COALESCE(dup_key, id::text), created_at, id) d
			ORDER BY COALESCE(doc_date, created_at::date) DESC, id LIMIT $4`,
			utilities.MaxLetterText, since, utilities.EnergyMarkerSQL, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (utilities.LetterDoc, error) { return scanLetterDoc(r) })
		return err
	})
	return out, err
}

// LetterDocument implements utilities.Letters.
func (a utilityLetters) LetterDocument(ctx context.Context, s scope.Scope, id uuid.UUID) (utilities.LetterDoc, error) {
	var out utilities.LetterDoc
	err := a.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = scanLetterDoc(tx.QueryRow(ctx, `SELECT `+letterDocColumns+` FROM documents WHERE id = $2 AND status = 'extracted'`,
			utilities.MaxLetterText, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return utilities.ErrNotFound
		}
		return err
	})
	return out, err
}

var _ utilities.Letters = utilityLetters{}
