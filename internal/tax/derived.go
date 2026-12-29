package tax

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Visibility hooks (spec §6.3, §9.1): when the owner shares or unshares a mail extraction or a
// document, the purchase rows derived from it follow in the same transaction. A purchase is shared
// only while every member is; an accepted household item stays household (the owner put it into
// the return explicitly, I2) and its evidence chip turns "hidden" through the resolver. The rows
// are taxpurchases's and taxinsurance's: each hook carries both stores (main sets them).

// ExtractionDerived implements mail.ExtractionDerived.
type ExtractionDerived struct {
	Purchases purport.Store
	Insurance insport.Store
}

// SetExtractionVisibility implements mail.ExtractionDerived.
func (d ExtractionDerived) SetExtractionVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	return memberVisibilityChanged(ctx, tx, d.Purchases, d.Insurance, memberExtraction, id, v)
}

// DocumentDerived implements documents.Derived.
type DocumentDerived struct {
	Purchases purport.Store
	Insurance insport.Store
}

// SetSubjectVisibility implements documents.Derived.
func (d DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberDocument {
		return nil
	}
	return memberVisibilityChanged(ctx, tx, d.Purchases, d.Insurance, memberDocument, id, v)
}

// DeleteSubject implements documents.Derived: the document leaves its purchases; a purchase left
// without members is deleted, or kept as orphaned when a line was accepted (R019).
func (d DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != memberDocument {
		return nil
	}
	if err := d.Insurance.DeleteDocumentBookings(ctx, tx, id); err != nil {
		return err
	}
	ids, err := d.Purchases.DeleteDocumentMembers(ctx, tx, id)
	if err != nil || len(ids) == 0 {
		return err
	}
	if err := d.Purchases.DropEmptyPurchases(ctx, tx, ids); err != nil {
		return err
	}
	return d.Purchases.RecomputeVisibility(ctx, tx, ids)
}

// memberVisibilityChanged moves the caller's member rows of a subject to v and recomputes the
// purchases they belong to.
func memberVisibilityChanged(ctx context.Context, tx pgx.Tx, pur purport.Store, ins insport.Store, kind string, id uuid.UUID,
	v scope.Visibility) error {
	if err := ins.SourceVisibility(ctx, tx, kind, id, v); err != nil {
		return err
	}
	ids, err := pur.SetMemberVisibility(ctx, tx, kind, id, v)
	if err != nil || len(ids) == 0 {
		return err
	}
	return pur.RecomputeVisibility(ctx, tx, ids)
}
