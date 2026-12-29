package finance

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Upkeep repairs of what older pipeline versions stored (run by UpkeepUserWorker, so they are the
// backfill after a deploy). Each is idempotent and leaves a person's own decisions alone.

// repairWalletMerchants re-reads the merchant of the caller's bookings filed under a payment
// intermediary («PAYPAL *SHOP» was the merchant «paypal» before the descriptor was read), forgets
// what the pipeline learned about intermediaries (a person's own answer stays), and sends the
// bookings the merchant step had filed by such a learned intermediary back to the categoriser.
// Returns how many bookings changed.
func repairWalletMerchants(ctx context.Context, tx pgx.Tx) (int, error) {
	keys := make([]string, 0, len(paymentIntermediaries))
	for k := range paymentIntermediaries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	rows, err := tx.Query(ctx, `SELECT id, counterparty, purpose, merchant_key FROM transactions
		WHERE owner_id = lh_user_id() AND merchant_key = ANY($1)`, keys)
	if err != nil {
		return 0, err
	}
	type fix struct {
		id uuid.UUID
		m  Merchant
	}
	var fixes []fix
	for rows.Next() {
		var id uuid.UUID
		var cp, purpose, key string
		if err := rows.Scan(&id, &cp, &purpose, &key); err != nil {
			rows.Close()
			return 0, err
		}
		if m, ok := normalizeMerchant(cp, purpose); ok && m.Key != key {
			fixes = append(fixes, fix{id, m})
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	// Bookings the merchant step filed by what the pipeline (not a person) learned about an
	// intermediary go back to the pipeline; read before the merchants change.
	ct, err := tx.Exec(ctx, `UPDATE transactions t SET category_key = NULL, category_source = NULL, category_confidence = NULL,
			category_rule_id = NULL, category_model = NULL, suggested_category = NULL, is_transfer = false, categorized_at = NULL,
			tax_tag = CASE WHEN t.tax_tag_manual THEN t.tax_tag END
		WHERE t.owner_id = lh_user_id() AND t.category_source = 'merchant' AND t.merchant_key = ANY($1) AND t.pre_pair IS NULL
		  AND NOT EXISTS (SELECT 1 FROM finance_merchants m WHERE m.owner_id = t.owner_id AND m.key = t.merchant_key
		                  AND m.source = 'user')`, keys)
	if err != nil {
		return 0, err
	}
	n := int(ct.RowsAffected())
	for _, f := range fixes {
		if err := setMerchant(ctx, tx, f.id, f.m); err != nil {
			return n, err
		}
	}
	if _, err := tx.Exec(ctx, `DELETE FROM finance_merchants WHERE owner_id = lh_user_id() AND source <> 'user'
		AND key = ANY($1)`, keys); err != nil {
		return n, err
	}
	return n + len(fixes), nil
}

// flagModelTransfers marks the caller's bookings the kNN or LLM step filed under transfers (but
// transfers.people, see guessedTransfer) as transfers (older versions left is_transfer false, so reports counted them as spending and
// income). Returns how many changed.
func flagModelTransfers(ctx context.Context, tx pgx.Tx) (int, error) {
	ct, err := tx.Exec(ctx, `UPDATE transactions SET is_transfer = true
		WHERE owner_id = lh_user_id() AND category_source IN ('knn', 'llm') AND split_part(category_key, '.', 1) = 'transfers'
		  AND category_key <> $1 AND NOT is_transfer`, catP2P)
	return int(ct.RowsAffected()), err
}
