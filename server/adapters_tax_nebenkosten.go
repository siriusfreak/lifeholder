package server

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// taxNebenkosten is tax.NebenkostenSource over documents (§9.34): the caller's own statements with
// their transcription and line items, and the payment method a visible document states. Both run
// in the caller's scope.
type taxNebenkosten struct{ docs *documents.Service }

func (a taxNebenkosten) OwnStatementDocuments(ctx context.Context, s scope.Scope) ([]tax.NKDocument, error) {
	docs, err := a.docs.StatementDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]tax.NKDocument, 0, len(docs))
	for _, d := range docs {
		items := make([]tax.NKItem, 0, len(d.Items))
		for _, it := range d.Items {
			items = append(items, tax.NKItem{Desc: it.Desc, Amount: it.Amount, Labour: it.Labour, Net: it.Net, VATRate: it.VATRate})
		}
		out = append(out, tax.NKDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Title: d.Title,
			Issuer: d.Issuer, IssuedOn: d.IssuedOn, CreatedAt: d.CreatedAt, Text: d.Text, Items: items})
	}
	return out, nil
}

func (a taxNebenkosten) PaymentHints(ctx context.Context, s scope.Scope, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	docs, err := a.docs.PaymentDocuments(ctx, s, documents.PaymentFilter{IDs: ids, Facts: true})
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID]string{}
	for _, d := range docs {
		if d.PaymentHint != "" {
			out[d.ID] = d.PaymentHint
		}
	}
	return out, nil
}

var _ tax.NebenkostenSource = taxNebenkosten{}
