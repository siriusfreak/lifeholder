package documents

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RelatedKey points at a record related to a document; Role says how ("evidence", "source", …).
type RelatedKey struct {
	Kind string
	ID   uuid.UUID
	Role string
}

// RelatedSource finds records related to a document that are not in evidence_links, such as the
// email a mail attachment came from. It runs inside the caller's scope (tx), so RLS keeps what the
// caller may not see out: the source email of a shared mail document is never returned to the
// spouse (§9.11). Implementations are wired in main.
type RelatedSource interface {
	RelatedTo(ctx context.Context, tx pgx.Tx, doc RelatedDoc) ([]RelatedKey, error)
}

// RelatedDoc is what a RelatedSource gets to know about the document.
type RelatedDoc struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	Source    Source
	SourceRef string
	// Invoice holds the payment signals of a document read from its e-invoice XML, else nil.
	Invoice *InvoiceSignals
}

// RefResolver turns keys of any kind into titled in-app links (refs.Registry, late-bound in main).
type RefResolver interface {
	Kinds() []string
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Related is one resolved related record.
type Related struct {
	refs.Ref
	Role string
}

// maxRelated bounds the related records of one document.
const maxRelated = 50

// Related lists what the document is linked to, as far as the caller may see it: evidence links
// (transactions, tax items, …) and the related sources (source email for its owner). Kinds
// without a resolver are skipped; a record the caller cannot see is simply absent.
func (s *Service) Related(ctx context.Context, sc scope.Scope, id uuid.UUID) ([]Related, error) {
	var out []Related
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var sourceRef, provider *string
		var owner uuid.UUID
		var source string
		var extracted []byte
		if err := tx.QueryRow(ctx, `SELECT owner_id, source, source_ref, extraction_provider,
				CASE WHEN extraction_provider = $2 THEN extracted END FROM documents WHERE id = $1`, id, EInvoiceProvider).
			Scan(&owner, &source, &sourceRef, &provider, &extracted); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		keys, err := evidenceKeys(ctx, tx, id)
		if err != nil {
			return err
		}
		doc := RelatedDoc{ID: id, OwnerID: owner, Source: Source(source), Invoice: invoiceSignals(provider, extracted)}
		if sourceRef != nil {
			doc.SourceRef = *sourceRef
		}
		for _, src := range s.related {
			more, err := src.RelatedTo(ctx, tx, doc)
			if err != nil {
				return fmt.Errorf("documents: related: %w", err)
			}
			keys = append(keys, more...)
		}
		if len(keys) == 0 || s.refs == nil {
			return nil
		}
		kinds := s.refs.Kinds()
		roles := map[refs.Key]string{}
		var ask []refs.Key
		for _, k := range keys {
			key := refs.Key{Kind: k.Kind, ID: k.ID}
			if !slices.Contains(kinds, k.Kind) || (k.Kind == SubjectKind && k.ID == id) {
				continue
			}
			if _, dup := roles[key]; dup {
				continue
			}
			roles[key] = k.Role
			ask = append(ask, key)
			if len(ask) == maxRelated {
				break
			}
		}
		if len(ask) == 0 {
			return nil
		}
		resolved, err := s.refs.Resolve(ctx, tx, ask)
		if err != nil {
			return err
		}
		for _, r := range resolved {
			out = append(out, Related{Ref: r, Role: roles[r.Key()]})
		}
		return nil
	})
	return out, err
}
