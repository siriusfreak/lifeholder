package finance

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ForecastReader implements port.ForecastReader for the forecast module: account balances and
// the caller's own invoices awaiting payment, read in the caller's scope.
type ForecastReader struct {
	db   DB
	rcpt *ReceiptService
}

var _ port.ForecastReader = ForecastReader{}

// AccountBalances implements port.ForecastReader.
func (r ForecastReader) AccountBalances(ctx context.Context, sc scope.Scope) ([]port.AccountBalance, error) {
	var out []port.AccountBalance
	err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, name, COALESCE(bank_name, ''), right(COALESCE(iban, ''), 4), kind,
				currency, visibility = 'household', balance::text, balance_at FROM accounts ORDER BY name, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a port.AccountBalance
			var bal *string
			if err := rows.Scan(&a.ID, &a.OwnerID, &a.Name, &a.BankName, &a.IBANTail, &a.Kind, &a.Currency, &a.Shared,
				&bal, &a.BalanceAt); err != nil {
				return err
			}
			if bal != nil {
				d, err := parseDecimal(*bal)
				if err != nil {
					return err
				}
				a.Balance = &d
			}
			out = append(out, a)
		}
		return rows.Err()
	})
	return out, err
}

// OpenInvoices implements port.ForecastReader: the caller's own invoices the matcher keeps as
// awaiting payment.
func (r ForecastReader) OpenInvoices(ctx context.Context, sc scope.Scope) ([]port.OpenInvoice, error) {
	if r.rcpt == nil {
		return nil, nil
	}
	list, err := r.rcpt.List(ctx, sc, ReceiptFilter{Scope: ListMine, Status: ReceiptAwaiting, Kind: mailport.PayableInvoice})
	if err != nil {
		return nil, err
	}
	out := make([]port.OpenInvoice, 0, len(list.Items))
	var mailIDs, docIDs []uuid.UUID
	for _, it := range list.Items {
		if it.OwnerID != sc.UserID || !it.Total.IsPositive() {
			continue
		}
		if it.Source == SourceDocument {
			docIDs = append(docIDs, it.ID)
		} else {
			mailIDs = append(mailIDs, it.ID)
		}
	}
	// How the mail or the document says it is paid (a body or transcription scan, own only): a
	// direct debit pays itself and is usually a known subscription already. The listing leaves the
	// documents' payment facts out, so they are read here.
	debit := map[uuid.UUID]bool{}
	if len(mailIDs) > 0 && r.rcpt.src != nil {
		hinted, err := r.rcpt.src.Payables(ctx, sc, mailport.PayableFilter{OwnOnly: true, IDs: mailIDs, WithHints: true})
		if err != nil {
			return nil, err
		}
		for _, p := range hinted {
			debit[p.ID] = p.PaymentHint == mailport.HintDebit
		}
	}
	// The invoices whose «pay by» to-do the matcher issued (task_state, own verdicts only).
	payBy := map[uuid.UUID]bool{}
	if len(mailIDs) > 0 {
		if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT extraction_id FROM finance_receipt_matches
				WHERE owner_id = lh_user_id() AND extraction_id = ANY($1) AND task_state IS NOT NULL`, mailIDs)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			for _, id := range ids {
				payBy[id] = true
			}
			return err
		}); err != nil {
			return nil, err
		}
	}
	if len(docIDs) > 0 {
		ds, err := r.rcpt.documentPayables(ctx, sc, DocumentFilter{OwnOnly: true, IDs: docIDs, Facts: true})
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			debit[d.ID] = d.PaymentHint == mailport.HintDebit
		}
	}
	for _, it := range list.Items {
		if it.OwnerID != sc.UserID || !it.Total.IsPositive() {
			continue
		}
		due := it.DueOn
		if due == nil {
			due = it.Payable.DueOn
		}
		out = append(out, port.OpenInvoice{ExtractionID: it.ID, Merchant: it.Merchant, Amount: it.Total,
			Currency: it.Currency, DueOn: due, Date: it.Date(), DirectDebit: debit[it.ID], Document: it.Source == SourceDocument,
			PayByTask: payBy[it.ID]})
	}
	return out, nil
}
