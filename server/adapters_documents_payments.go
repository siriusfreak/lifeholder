package server

import (
	"context"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// financeDocumentSource is finance.DocumentPayables over documents.Service.PaymentDocuments: the
// receipts and invoices among the documents, read in the caller's scope (RLS decides).
type financeDocumentSource struct{ docs *documents.Service }

var _ finance.DocumentPayables = financeDocumentSource{}

func (a financeDocumentSource) PaymentDocuments(ctx context.Context, s scope.Scope, f finance.DocumentFilter) ([]finance.PayDocument, error) {
	ds, err := a.docs.PaymentDocuments(ctx, s, documents.PaymentFilter{OwnOnly: f.OwnOnly, IDs: f.IDs, Facts: f.Facts})
	if err != nil {
		return nil, err
	}
	out := make([]finance.PayDocument, len(ds))
	for i, d := range ds {
		items := make([]mailport.PayableItem, len(d.Items))
		for j, it := range d.Items {
			items[j] = mailport.PayableItem{Desc: it.Desc, Qty: it.Qty, Amount: it.Amount, Net: it.Net, VATRate: it.VATRate}
		}
		out[i] = finance.PayDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Source: string(d.Source),
			Kind: d.Kind, Title: d.Title, Filename: d.Filename, Issuer: d.Issuer, Date: d.Date, Total: d.Total,
			Currency: d.Currency, Items: items, Deadline: d.Deadline, Refs: d.Refs, AccountRefs: d.AccountRefs, IBANs: d.IBANs, CardLast4: d.CardLast4,
			PaymentHint: d.PaymentHint, PaidStated: d.PaidStated, CreatedAt: d.CreatedAt}
	}
	return out, nil
}
