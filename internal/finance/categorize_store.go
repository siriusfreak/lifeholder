package finance

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// pendingRow is a transaction the pipeline has not decided yet.
type pendingRow struct {
	candidate
	vis      scope.Visibility
	embedded bool
	applied  bool // the categoriser's decision was stored (the booking was still pending)
}

// pendingCandidates returns the caller's transactions the pipeline has not looked at yet.
func pendingCandidates(ctx context.Context, tx pgx.Tx, limit int) ([]pendingRow, error) {
	return candidatesWhere(ctx, tx, `NOT needs_review`, limit)
}

// queuedCandidates returns the caller's transactions waiting in the review queue that no one
// categorised (see Categorizer.requeue).
func queuedCandidates(ctx context.Context, tx pgx.Tx, limit int) ([]pendingRow, error) {
	return candidatesWhere(ctx, tx, `needs_review AND pre_pair IS NULL`, limit)
}

func candidatesWhere(ctx context.Context, tx pgx.Tx, where string, limit int) ([]pendingRow, error) {
	// The categorisation input names the other side by its display name when that is a real name
	// (a nameless booking may have one derived from the IBAN or the bank payload), never by a code
	// text such as «Kartenzahlung …1234».
	rows, err := tx.Query(ctx, `SELECT id, owner_id, account_id, amount::text,
		CASE WHEN counterparty = '' AND display_name_source IN ('iban', 'party') THEN display_name ELSE counterparty END,
		COALESCE(counterparty_iban, ''),
		COALESCE(creditor_id, ''), purpose, COALESCE(bank_tx_code, ''),
		CASE WHEN hidden_by IS NOT NULL THEN 'private' ELSE visibility END, embedding IS NOT NULL
		FROM transactions WHERE owner_id = lh_user_id() AND category_source IS NULL AND `+where+`
		ORDER BY booking_date DESC, id LIMIT $1 FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pendingRow
	for rows.Next() {
		var p pendingRow
		var amount, v string
		if err := rows.Scan(&p.ID, &p.OwnerID, &p.AccountID, &amount, &p.Counterparty, &p.CounterpartyIBAN, &p.CreditorID, &p.Purpose,
			&p.BankTxCode, &v, &p.embedded); err != nil {
			return nil, err
		}
		if p.Amount, err = parseDecimal(amount); err != nil {
			return nil, err
		}
		p.vis = scope.Visibility(v)
		out = append(out, p)
	}
	return out, rows.Err()
}
