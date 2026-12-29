package server

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
)

// einvoicePayments is documents.RelatedSource for documents read from an e-invoice (ZUGFeRD,
// XRechnung): the bank transactions that look like its payment, by the exact amount due together
// with the payee IBAN, the invoice number / remittance reference in the purpose, or the SEPA
// mandate of a direct debit. The amount is always required: a recurring bill repeats its contract
// number and payee every month, so IBAN plus reference alone would offer other months. It reads finance's transactions inside the caller's scope, so RLS
// shows only bookings the caller may see; finance's resolver titles them.
type einvoicePayments struct{}

var _ documents.RelatedSource = einvoicePayments{}

// maxInvoicePayments bounds the candidates listed for one invoice (instalments, a re-booking).
const maxInvoicePayments = 3

// minRefLen keeps short invoice numbers ("42") from matching any purpose.
const minRefLen = 4

func (einvoicePayments) RelatedTo(ctx context.Context, tx pgx.Tx, d documents.RelatedDoc) ([]documents.RelatedKey, error) {
	inv := d.Invoice
	if inv == nil || inv.Payable.IsZero() || inv.Currency == "" {
		return nil, nil
	}
	var refs []string
	for _, r := range []string{inv.Number, inv.Reference} {
		if r = strings.ToLower(strings.Join(strings.Fields(r), "")); len(r) >= minRefLen {
			refs = append(refs, r)
		}
	}
	if refs == nil {
		refs = []string{}
	}
	anchor := inv.IssueDate
	if inv.DueDate != nil {
		anchor = *inv.DueDate
	}
	// A payment is a debit of the amount due; a credit note's refund is a credit.
	amount := inv.Payable.Neg()
	rows, err := tx.Query(ctx, `SELECT $1::text, id FROM (
			SELECT id, amount = $3 AS same_amount, booking_date,
			       EXISTS (SELECT 1 FROM unnest($6::text[]) r
			               WHERE position(r IN lower(replace(purpose, ' ', ''))) > 0) AS has_ref,
			       ($5 <> '' AND COALESCE(counterparty_iban, '') = $5) AS same_iban,
			       ($7 <> '' AND COALESCE(mandate_ref, '') = $7) AS same_mandate
			FROM transactions
			WHERE currency = $2 AND booking_date BETWEEN $4::date - 30 AND $4::date + 180) t
		WHERE same_amount AND (same_iban OR has_ref OR same_mandate)
		ORDER BY same_iban DESC, abs(booking_date - $8::date), id
		LIMIT $9`,
		finance.SubjectTransaction, inv.Currency, amount, inv.IssueDate, inv.IBAN, refs, inv.MandateRef, anchor,
		maxInvoicePayments)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []documents.RelatedKey
	for rows.Next() {
		var k documents.RelatedKey
		if err := rows.Scan(&k.Kind, &k.ID); err != nil {
			return nil, err
		}
		k.Role = "payment"
		out = append(out, k)
	}
	return out, rows.Err()
}
