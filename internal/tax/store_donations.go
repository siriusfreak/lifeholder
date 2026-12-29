package tax

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	unterhaltport "github.com/siriusfreak/lifeholder/internal/taxunterhalt/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the core's R088 items a donation's booking takes along; the donations are taxunterhalt's.

// DonationDerived implements finance.Derived for the donation register (§9.35, R088/R089): when the
// owner makes an account private or deletes it, the donations detected on its bookings and their
// still-suggested R088 items turn private (or go) in the same transaction, so the spouse no longer
// sees the payee and amount. A confirmed item stays: it is the owner's decision what the joint
// return holds. The R089 to-dos follow through tasks.TransactionDerived. main adds it to finance's
// Derived.
type DonationDerived struct {
	// Donations is taxunterhalt's store (main sets it).
	Donations unterhaltport.Store
}

// donationItems returns the caller's suggested R088 items of these bookings.
func donationItems(ctx context.Context, tx pgx.Tx, ids []uuid.UUID, onlyHousehold bool) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM tax_items WHERE owner_id = lh_user_id() AND origin = 'rule:de:R088'
		AND status = 'suggested' AND origin_key = ANY (SELECT 'transaction:' || i::text FROM unnest($1::uuid[]) AS i)
		AND (NOT $2 OR visibility = 'household')`, ids, onlyHousehold)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// SetSubjectsVisibility implements finance.Derived (subjectKind "transaction").
func (d DonationDerived) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberTransaction || v != scope.Private || len(ids) == 0 {
		return nil // a newly shared booking is shared by the next refresh
	}
	if err := d.Donations.PrivatiseDonations(ctx, tx, ids); err != nil {
		return err
	}
	items, err := donationItems(ctx, tx, ids, true)
	if err != nil {
		return err
	}
	for _, id := range items {
		if _, err := tx.Exec(ctx, `UPDATE tax_items SET visibility = 'private' WHERE id = $1`, id); err != nil {
			return err
		}
		if err := setItemEvidenceVisibility(ctx, tx, id, scope.Private); err != nil {
			return err
		}
	}
	return nil
}

// DeleteSubjects implements finance.Derived: the donations and their suggestions go.
func (d DonationDerived) DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error {
	if subjectKind != memberTransaction || len(ids) == 0 {
		return nil
	}
	if err := d.Donations.DeleteDonations(ctx, tx, ids); err != nil {
		return err
	}
	items, err := donationItems(ctx, tx, ids, false)
	if err != nil {
		return err
	}
	for _, id := range items {
		if err := deleteOwnItem(ctx, tx, id); err != nil {
			return err
		}
	}
	return nil
}
