package documents

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Evidence is the shared writer of evidence links for units (ADR 0002 §5a): a link between two
// records (from_kind:from_id → to_kind:to_id, a role, a confidence) in the caller's transaction,
// under its scope. It applies the composition's record kinds: both kinds must be known (a core
// kind or one a unit declares), and a household-visible link where either end is a private-only
// kind (an email, a dunning letter, a unit's private kind) is refused, so a unit's link can never
// show the household that a private record exists. The database's checks on evidence_links stay
// the backstop for the core kinds.
type Evidence struct {
	vocab func() (*vocab.Registry, bool)
}

// NewEvidence is the writer of the unit of h; call it in Build. It reads the composition's
// vocabulary through a Lazy port, so it works once the platform has published it (before any
// request or job runs).
func NewEvidence(h host.Node) *Evidence {
	return &Evidence{vocab: host.Lazy[*vocab.Registry](h)}
}

// EvidenceLink is one link.
type EvidenceLink struct {
	From refs.Key
	To   refs.Key
	// Role is what the link says ("evidence" when empty), ^[a-z][a-z0-9_]*$.
	Role string
	// Confidence is in [0, 1]; nil for none.
	Confidence *float64
	// Visibility is scope.Private when empty.
	Visibility scope.Visibility
}

// ErrNoVocabulary answers a link written before the platform published the record kinds.
var ErrNoVocabulary = errors.New("documents: evidence links need the composition's record kinds, which are not published yet")

// Check reports what is wrong with l, without writing it.
func (e *Evidence) Check(l EvidenceLink) error {
	reg, ok := e.vocab()
	if !ok || reg == nil {
		return ErrNoVocabulary
	}
	if l.Visibility == "" {
		l.Visibility = scope.Private
	}
	if !l.Visibility.Valid() {
		return fmt.Errorf("documents: visibility %q", l.Visibility)
	}
	if l.From.ID == uuid.Nil || l.To.ID == uuid.Nil {
		return errors.New("documents: an evidence link needs both record ids")
	}
	for _, k := range []string{l.From.Kind, l.To.Kind} {
		if err := reg.CheckKind(k); err != nil {
			return err
		}
		if err := reg.CheckVisibility(k, l.Visibility); err != nil {
			return err
		}
	}
	return nil
}

// Link writes l for the member of sc in tx (an existing link of the member with the same ends and
// role gets l's confidence and visibility).
func (e *Evidence) Link(ctx context.Context, tx pgx.Tx, sc scope.Scope, l EvidenceLink) error {
	if err := e.Check(l); err != nil {
		return err
	}
	if err := sc.Validate(); err != nil {
		return err
	}
	if l.Role == "" {
		l.Role = "evidence"
	}
	if l.Visibility == "" {
		l.Visibility = scope.Private
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role, confidence)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role)
		DO UPDATE SET confidence = EXCLUDED.confidence, visibility = EXCLUDED.visibility`,
		sc.UserID, sc.HouseholdID, string(l.Visibility), l.From.Kind, l.From.ID, l.To.Kind, l.To.ID, l.Role, l.Confidence)
	return err
}

// Unlink removes the member's link between the two records with the role ("evidence" when empty).
func (e *Evidence) Unlink(ctx context.Context, tx pgx.Tx, sc scope.Scope, from, to refs.Key, role string) error {
	if role == "" {
		role = "evidence"
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = $1 AND from_kind = $2 AND from_id = $3
		AND to_kind = $4 AND to_id = $5 AND role = $6`, sc.UserID, from.Kind, from.ID, to.Kind, to.ID, role)
	return err
}
