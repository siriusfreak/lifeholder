package finance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.TaxPurchases = TaxReader{}

// accountKindSQL derives port.Outflow.AccountKind from the account's bank and name: Klarna is a
// connected account of its own (its rows are the purchases, the bank's debit to Klarna only
// settles them), a credit-card account books card payments.
const accountKindSQL = `CASE WHEN a.kind = 'cash' THEN 'cash'
	WHEN COALESCE(a.bank_name, '') || ' ' || a.name ~* 'klarna' THEN 'klarna'
	WHEN COALESCE(a.bank_name, '') || ' ' || a.name ~* '(kredit|credit)[ -]?(karte|card)|\mvisa\M|mastercard|american express|\mamex\M'
	THEN 'card' ELSE 'bank' END`

// Outflows implements port.TaxPurchases: the range scan (own or all visible bookings, payments
// only unless WithInflows) plus the bookings named by IDs, each at most once, by date. Each
// booking carries how its story nets it (the owner's finance_story_members row, under RLS).
func (r TaxReader) Outflows(ctx context.Context, sc scope.Scope, f port.OutflowFilter) ([]port.Outflow, error) {
	var from, to, ids any
	if !f.From.IsZero() {
		from = f.From
	}
	if !f.To.IsZero() {
		to = f.To
	}
	if f.IDs != nil {
		ids = f.IDs
	}
	scan := f.IDs == nil || !f.From.IsZero() || !f.To.IsZero()
	var out []port.Outflow
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// A booking hidden from some members is shared with nobody, and Hidden only for its owner (hide.go).
		rows, err := tx.Query(ctx, `SELECT t.id, t.owner_id, t.account_id, t.visibility = 'household' AND t.hidden_by IS NULL,
				`+accountKindSQL+`,
				t.booking_date, t.amount::text, t.currency, COALESCE(NULLIF(t.display_name, ''), t.counterparty), t.purpose,
				COALESCE(t.counterparty_iban, ''), COALESCE(t.creditor_id, ''), COALESCE(t.mandate_ref, ''), t.merchant_key,
				t.merchant_name, COALESCE(t.category_key, ''), COALESCE(t.tax_tag, ''), t.is_transfer,
				COALESCE(sm.net, ''), sm.anchor_tx_id,
				COALESCE(sm.visibility = 'household', false), t.hidden_by IS NOT NULL AND t.owner_id = lh_user_id()
			FROM transactions t JOIN accounts a ON a.id = t.account_id
			LEFT JOIN finance_story_members sm ON sm.tx_id = t.id AND sm.owner_id = t.owner_id AND sm.net <> 'own'
			WHERE ($6::uuid[] IS NOT NULL AND t.id = ANY($6))
			   OR ($1 AND ($2::date IS NULL OR t.booking_date >= $2) AND ($3::date IS NULL OR t.booking_date <= $3)
			       AND (NOT $4 OR t.owner_id = lh_user_id()) AND ($5 OR t.amount < 0))
			ORDER BY t.booking_date, t.id`, scan, from, to, f.OwnOnly, f.WithInflows, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o port.Outflow
			var amount string
			var anchor *uuid.UUID
			if err := rows.Scan(&o.ID, &o.OwnerID, &o.AccountID, &o.Shared, &o.AccountKind, &o.BookingDate, &amount,
				&o.Currency, &o.Name, &o.Purpose, &o.CounterpartyIBAN, &o.CreditorID, &o.MandateRef, &o.MerchantKey,
				&o.MerchantName, &o.CategoryKey, &o.TaxTag, &o.IsTransfer, &o.StoryNet, &anchor, &o.StoryShared, &o.Hidden); err != nil {
				return err
			}
			if o.Amount, err = parseDecimal(amount); err != nil {
				return err
			}
			if anchor != nil && o.StoryNet == port.StoryNetPurchase && *anchor != o.ID {
				o.StoryAnchor = *anchor
			} else if o.StoryNet == port.StoryNetPurchase {
				o.StoryNet = "" // a purchase net against nothing visible counts as it is
			}
			out = append(out, o)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		return addOutflowParts(ctx, tx, out)
	})
	return out, err
}

// addOutflowParts fills Outflow.Parts of the split bookings (§9.47), with the item names the caller
// may see.
func addOutflowParts(ctx context.Context, tx pgx.Tx, out []port.Outflow) error {
	ids := make([]uuid.UUID, len(out))
	for i, o := range out {
		ids[i] = o.ID
	}
	parts, _, err := loadSplitParts(ctx, tx, ids)
	if err != nil || len(parts) == 0 {
		return err
	}
	for i := range out {
		ps, ok := parts[out[i].ID]
		if !ok {
			continue
		}
		out[i].Parts = make([]port.OutflowPart, len(ps))
		for j, p := range ps {
			out[i].Parts[j] = port.OutflowPart{CategoryKey: p.Category, Amount: p.Amount, TaxTag: string(p.TaxTag),
				PersonID: p.PersonID, Remainder: p.Remainder, Label: p.Label, LabelShared: p.LabelShared,
				ItemIndex: p.ItemIndex, SourceID: p.SourceID}
		}
	}
	return nil
}

// ReceiptMatches implements port.TaxPurchases over finance_receipt_matches (RLS: the verdicts of
// the caller's own extractions and of the household's shared ones).
func (r TaxReader) ReceiptMatches(ctx context.Context, sc scope.Scope, extractionIDs []uuid.UUID) (map[uuid.UUID]port.ReceiptMatch, error) {
	out := map[uuid.UUID]port.ReceiptMatch{}
	if len(extractionIDs) == 0 {
		return out, nil
	}
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT extraction_id, status, COALESCE(paid_method, ''), COALESCE(reason, ''), manual
			FROM finance_receipt_matches WHERE extraction_id = ANY($1)
			ORDER BY extraction_id, (owner_id = lh_user_id()) DESC`, extractionIDs)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var m port.ReceiptMatch
			if err := rows.Scan(&id, &m.Status, &m.PaidMethod, &m.Reason, &m.Manual); err != nil {
				return err
			}
			if _, seen := out[id]; !seen {
				out[id] = m
			}
		}
		return rows.Err()
	})
	return out, err
}
