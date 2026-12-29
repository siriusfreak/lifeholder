package tax

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	insport "github.com/siriusfreak/lifeholder/internal/taxinsurance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The insurance register's records are taxinsurance's (taxinsurance/port): the core reads and
// writes them through port.Store. The policies' items (R036) and their status are the core's.
type (
	InsuranceStatus  = insport.InsuranceStatus
	Insurance        = insport.Insurance
	InsuranceYear    = insport.InsuranceYear
	InsuranceBooking = insport.InsuranceBooking
)

const (
	SubjectInsurance   = insport.SubjectInsurance
	InsuranceDetected  = insport.InsuranceDetected
	InsuranceConfirmed = insport.InsuranceConfirmed
	InsuranceDismissed = insport.InsuranceDismissed
	InsuranceEnded     = insport.InsuranceEnded
)

var (
	ErrPortionExceeded = insport.ErrPortionExceeded
)

// insuranceItemStatus is the status a policy's items take (single source of truth): a policy the person
// confirmed (or typed, or marked ended) counts, its items are confirmed; a detected or dismissed one
// does not, its items are suggestions. A part the person rejected stays rejected either way.
func insuranceItemStatus(st InsuranceStatus) ItemStatus {
	if st == InsuranceConfirmed || st == InsuranceEnded {
		return ItemConfirmed
	}
	return ItemSuggested
}

// insuranceItemStatusSQL is itemStatus over tax_insurances alias i.
const insuranceItemStatusSQL = `CASE WHEN i.status IN ('confirmed', 'ended') THEN 'confirmed' ELSE 'suggested' END`

// syncInsuranceItems sets the R036 items the caller may change to their policy's status
// (itemStatus): of one year and one policy, nil for all. Rejected parts stay, and a private
// policy never moves another person's item (only its owner sees it). It returns how many items
// changed.
func syncInsuranceItems(ctx context.Context, tx pgx.Tx, yearID, insuranceID *uuid.UUID) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE tax_items t SET status = `+insuranceItemStatusSQL+` FROM tax_insurances i
		WHERE t.insurance_id = i.id AND t.origin = 'rule:de:R036' AND t.status <> 'rejected'
		  AND (i.visibility = 'household' OR t.owner_id = i.owner_id)
		  AND t.status <> `+insuranceItemStatusSQL+`
		  AND ($1::uuid IS NULL OR t.tax_year_id = $1) AND ($2::uuid IS NULL OR t.insurance_id = $2)`,
		yearID, insuranceID)
	return tag.RowsAffected(), err
}

// followInsuranceStatus sets the in-memory status of a snapshot's R036 items to their visible
// policy's (itemStatus), so the sheet, the Höchstbetrag and the findings read the policy even
// before an evaluation has written it. A private policy moves its owner's items only
// (syncInsuranceItems).
func followInsuranceStatus(items []Item, ins []InsuranceView) {
	if len(ins) == 0 {
		return
	}
	pol := make(map[uuid.UUID]*Insurance, len(ins))
	for i := range ins {
		pol[ins[i].ID] = &ins[i].Insurance
	}
	for i := range items {
		it := &items[i]
		if it.InsuranceID == nil || it.Origin != "rule:R036" || it.Status == ItemRejected {
			continue
		}
		if p, ok := pol[*it.InsuranceID]; ok && (p.Visibility == scope.Household || it.OwnerID == p.OwnerID) {
			it.Status = insuranceItemStatus(p.Status)
		}
	}
}

// followInsuranceVisibility moves the caller's items of a policy to its new visibility: its
// suggestions and its R036 parts, whose confirmed status is the policy's (itemStatus), not a
// decision of their own. A policy gone private also takes the spouse's confirmed household R036
// parts back to suggestions (syncInsuranceItems no longer confirms them, her next evaluation
// prunes them), so she does not keep seeing a policy she can no longer see.
func followInsuranceVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `WITH moved AS (
			UPDATE tax_items SET visibility = $2 WHERE insurance_id = $1 AND owner_id = lh_user_id()
			  AND visibility <> $2 AND (status = 'suggested' OR (origin = 'rule:de:R036' AND status <> 'rejected'))
			RETURNING id)
		UPDATE evidence_links SET visibility = $2 WHERE from_kind = $3 AND owner_id = lh_user_id()
		  AND from_id IN (SELECT id FROM moved)`, id, string(v), SubjectItem); err != nil {
		return err
	}
	if v != scope.Private {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE tax_items SET status = 'suggested' WHERE insurance_id = $1
		AND origin = 'rule:de:R036' AND status = 'confirmed' AND owner_id <> lh_user_id()`, id)
	return err
}

// dropInsuranceItems takes a deleted policy's items with it: the spouse's household R036 parts
// become suggestions (her next evaluation prunes them), the caller's suggestions and R036 parts go
// with their evidence links.
func dropInsuranceItems(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `UPDATE tax_items SET status = 'suggested' WHERE insurance_id = $1
		AND origin = 'rule:de:R036' AND status = 'confirmed' AND owner_id <> lh_user_id()`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = $1 AND owner_id = lh_user_id()
		AND from_id IN (SELECT id FROM tax_items WHERE insurance_id = $2 AND owner_id = lh_user_id()
		                AND (status = 'suggested' OR origin = 'rule:de:R036'))`,
		SubjectItem, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tax_items WHERE insurance_id = $1 AND owner_id = lh_user_id()
		AND (status = 'suggested' OR origin = 'rule:de:R036')`, id); err != nil {
		return err
	}
	return nil
}

// rekeyLegacyVorsorge moves the caller's Vorsorge items of the subscription rule (R014 before the
// insurance register) onto their policy (spec §2.3 data step): a decided item keeps its status and
// becomes the policy's main part, so R036 sees it as decided; a still-suggested one is dropped (R036
// suggests it again from the register).
func (s *Service) rekeyLegacyVorsorge(ctx context.Context, tx pgx.Tx) (int, error) {
	rows, err := tx.Query(ctx, `SELECT i.id, i.tax_year_id, i.status, t.id, t.ins_type
		FROM tax_items i JOIN tax_insurances t
		  ON t.subscription_id::text = substr(i.origin_key, length('subscription:') + 1) AND t.owner_id = i.owner_id
		WHERE i.owner_id = lh_user_id() AND i.origin = 'rule:de:R014' AND i.category LIKE 'vors.%'
		  AND i.origin_key LIKE 'subscription:%'`)
	if err != nil {
		return 0, err
	}
	type legacy struct {
		item, year, ins uuid.UUID
		status, typ     string
	}
	ls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (legacy, error) {
		var l legacy
		err := r.Scan(&l.item, &l.year, &l.status, &l.ins, &l.typ)
		return l, err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range ls {
		if ItemStatus(l.status) == ItemSuggested {
			if err := deleteOwnItem(ctx, tx, l.item); err != nil {
				return n, err
			}
			n++
			continue
		}
		key := "insurance:" + l.ins.String() + ":" + partMain
		// A suggestion R036 made meanwhile for the same part gives way to the decided item.
		if _, err := tx.Exec(ctx, `DELETE FROM tax_items WHERE tax_year_id = $1 AND origin = 'rule:de:R036' AND origin_key = $2
			AND status = 'suggested' AND owner_id = lh_user_id()`, l.year, key); err != nil {
			return n, err
		}
		def := TypeOf(l.typ)
		cat, kz := CatVersicherung, ""
		if def.Category.IsVorsorge() {
			cat, kz = def.Category, def.Kz
		}
		if err := checkValues(fieldValue{taxsys.FieldItemCategory, string(cat), false},
			fieldValue{taxsys.FieldItemFormRef, kz, true}); err != nil {
			return n, err
		}
		tag, err := tx.Exec(ctx, `UPDATE tax_items i SET origin = 'rule:de:R036', origin_key = $2, insurance_id = $3,
			category = $4, kz = $5, form_ref = $5 WHERE i.id = $1 AND i.owner_id = lh_user_id()
			  AND NOT EXISTS (SELECT 1 FROM tax_items o WHERE o.tax_year_id = i.tax_year_id AND o.origin = 'rule:de:R036'
			                  AND o.origin_key = $2)`, l.item, key, l.ins, string(cat), nullStr(kz))
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
		// The person decided the item: the policy, whose status its items take, is reviewed too.
		if tag.RowsAffected() > 0 && ItemStatus(l.status) == ItemConfirmed {
			if err := s.insurance.ConfirmDetected(ctx, tx, l.ins); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}
