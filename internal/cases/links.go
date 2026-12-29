package cases

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A document's cases as documents_plan_meta changes them (documents.CaseLinks, adapted in
// server): in the plan's transaction, with the page's own rules (the case and the document
// visible to the caller, the entry's visibility from both). Only the caller's own entry of a
// document is taken out, so its revert can put back exactly what was there.

// DocumentEntry is the caller's entry of a document in a case, as it was before it was taken out.
type DocumentEntry struct {
	OccurredOn *time.Time
	Note       string
	Origin     string
}

// DocumentInCase says whether the caller's own entry of the document is in the visible case;
// ErrNotFound when the caller cannot see the case.
func (s *Service) DocumentInCase(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID) (bool, error) {
	if _, err := getCase(ctx, tx, caseID); err != nil {
		return false, err
	}
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM case_items WHERE case_id = $1 AND owner_id = $2
		AND subject_kind = $3 AND subject_id = $4)`, caseID, sc.UserID, ItemDocument, docID).Scan(&ok)
	return ok, err
}

// LinkDocument adds the document to the visible case as the caller's entry (the page's AddItem),
// with e's day, note and origin when it puts back an entry taken out before.
func (s *Service) LinkDocument(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID, e DocumentEntry) error {
	c, err := getCase(ctx, tx, caseID)
	if err != nil {
		return err
	}
	in := ItemInput{Kind: ItemDocument, SubjectID: &docID, Note: e.Note, OccurredOn: e.OccurredOn}
	origin := e.Origin
	if origin == "" {
		origin = "manual"
	}
	if err := s.addItem(ctx, tx, sc, c, in, origin); err != nil {
		return err
	}
	return s.publish(ctx, tx, sc, KindChanged, c)
}

// UnlinkDocument takes the caller's own entry of the document out of the visible case; ok is false
// when there is none.
func (s *Service) UnlinkDocument(ctx context.Context, tx pgx.Tx, sc scope.Scope, caseID, docID uuid.UUID) (DocumentEntry, bool, error) {
	c, err := getCase(ctx, tx, caseID)
	if err != nil {
		return DocumentEntry{}, false, err
	}
	var e DocumentEntry
	err = tx.QueryRow(ctx, `DELETE FROM case_items WHERE case_id = $1 AND owner_id = $2 AND subject_kind = $3
		AND subject_id = $4 RETURNING occurred_on, note, origin`, caseID, sc.UserID, ItemDocument, docID).
		Scan(&e.OccurredOn, &e.Note, &e.Origin)
	if errors.Is(err, pgx.ErrNoRows) {
		return DocumentEntry{}, false, nil
	}
	if err != nil {
		return DocumentEntry{}, false, err
	}
	return e, true, s.publish(ctx, tx, sc, KindChanged, c)
}

// CaseVisibility is the visible case's visibility; ErrNotFound when the caller cannot see it.
func (s *Service) CaseVisibility(ctx context.Context, tx pgx.Tx, caseID uuid.UUID) (scope.Visibility, error) {
	c, err := getCase(ctx, tx, caseID)
	if err != nil {
		return "", err
	}
	return c.Visibility, nil
}
