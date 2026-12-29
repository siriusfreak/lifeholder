package server

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	shipport "github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters from the providers to the purchase register's sources (spec §4). They copy fields;
// visibility always travels with the record. Every read is in the caller's scope.

// taxMailPurchases is tax.MailPurchaseSource over mail/port.Payables: the caller's own receipts,
// orders and invoices, orders without a total included, with the payment hints.
type taxMailPurchases struct{ payables mailport.Payables }

func (a taxMailPurchases) MailPurchases(ctx context.Context, s scope.Scope, f tax.MailPurchaseFilter) ([]tax.MailPurchase, error) {
	in, err := a.payables.Payables(ctx, s, mailport.PayableFilter{OwnOnly: true, IDs: f.IDs, WithHints: true,
		IncludeNoTotal: true, From: f.From, To: f.To})
	if err != nil {
		return nil, err
	}
	out := make([]tax.MailPurchase, 0, len(in))
	for _, p := range in {
		m := tax.MailPurchase{ID: p.ID, OwnerID: p.OwnerID, Visibility: p.Visibility, Kind: p.Kind, Merchant: p.Merchant,
			OrderRef: p.OrderRef, Currency: p.Currency, Date: p.Date(), DeliveredOn: p.DeliveredOn, PaymentHint: p.PaymentHint}
		if !p.NoTotal {
			t := p.Total
			m.Total = &t
		}
		for _, it := range p.Items {
			m.Items = append(m.Items, tax.PurchaseItem{Desc: it.Desc, Qty: it.Qty, Amount: it.Amount})
		}
		for _, d := range p.Documents {
			m.DocumentIDs = append(m.DocumentIDs, d.ID)
		}
		out = append(out, m)
	}
	return out, nil
}

// taxDocumentPurchases is tax.DocumentPurchaseSource over the documents service (own documents,
// extracted fields only; the transcription only for the insurance pass).
type taxDocumentPurchases struct{ docs *documents.Service }

func (a taxDocumentPurchases) DocumentPurchases(ctx context.Context, s scope.Scope, from, to time.Time, ids []uuid.UUID) ([]tax.DocumentPurchase, error) {
	in, err := a.docs.PurchaseDocuments(ctx, s, from, to, ids)
	if err != nil {
		return nil, err
	}
	out := make([]tax.DocumentPurchase, 0, len(in))
	for _, d := range in {
		p := tax.DocumentPurchase{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, DocType: d.DocType,
			Title: d.Title, IssuerName: d.IssuerName, IssuerVATID: d.IssuerVATID, Currency: d.Currency,
			IssuedOn: d.IssuedOn, Total: d.Total, TaxCategory: d.TaxCategory, TaxPerson: d.TaxPerson}
		for _, v := range d.VAT {
			p.VAT = append(p.VAT, tax.VATPart{Rate: v.Rate, Amount: v.Amount})
		}
		for _, it := range d.Items {
			pi := tax.PurchaseItem{Desc: it.Desc, Qty: it.Qty, Amount: it.Amount, Labour: it.Labour, Net: it.Net}
			if it.VATRate != nil { // documents: percent; tax: a fraction
				r := it.VATRate.Div(decimal.NewFromInt(100))
				pi.VATRate = &r
			}
			p.Items = append(p.Items, pi)
		}
		out = append(out, p)
	}
	return out, nil
}

func (a taxDocumentPurchases) InsuranceText(ctx context.Context, s scope.Scope, id uuid.UUID) (string, error) {
	t, err := a.docs.InsuranceText(ctx, s, id)
	if errors.Is(err, documents.ErrNotFound) {
		return "", tax.ErrNotFound
	}
	return t, err
}

// taxOutflows is tax.BankOutflowSource and tax.ReceiptMatchSource over finance/port.TaxPurchases.
type taxOutflows struct{ finance finport.TaxPurchases }

func (a taxOutflows) Outflows(ctx context.Context, s scope.Scope, f tax.OutflowFilter) ([]tax.Outflow, error) {
	in, err := a.finance.Outflows(ctx, s, finport.OutflowFilter{From: f.From, To: f.To, OwnOnly: f.OwnOnly,
		WithInflows: f.WithInflows, IDs: f.IDs})
	if err != nil {
		return nil, err
	}
	out := make([]tax.Outflow, 0, len(in))
	for _, o := range in {
		var parts []tax.OutflowPart
		for _, p := range o.Parts {
			parts = append(parts, tax.OutflowPart{CategoryKey: p.CategoryKey, Amount: p.Amount, TaxTag: p.TaxTag, Label: p.Label,
				LabelShared: p.LabelShared, Remainder: p.Remainder, SourceID: p.SourceID, ItemIndex: p.ItemIndex})
		}
		out = append(out, tax.Outflow{Parts: parts, ID: o.ID, OwnerID: o.OwnerID, AccountID: o.AccountID, Shared: o.Shared,
			AccountKind: accountKind(o.AccountKind), BookingDate: o.BookingDate, Amount: o.Amount, Currency: o.Currency,
			Name: o.Name, Purpose: o.Purpose, CounterpartyIBAN: o.CounterpartyIBAN, CreditorID: o.CreditorID,
			MandateRef: o.MandateRef, MerchantKey: o.MerchantKey, MerchantName: o.MerchantName, CategoryKey: o.CategoryKey,
			TaxTag: o.TaxTag, IsTransfer: o.IsTransfer, StoryNone: o.StoryNet == finport.StoryNetNone,
			StoryOf: o.StoryAnchor})
	}
	return out, nil
}

func accountKind(k string) string {
	switch k {
	case finport.AccountKlarna:
		return tax.AccountKlarna
	case finport.AccountCard:
		return tax.AccountCard
	case finport.AccountCash:
		return tax.AccountCash
	}
	return tax.AccountBank
}

func (a taxOutflows) ReceiptMatches(ctx context.Context, s scope.Scope, ids []uuid.UUID) (map[uuid.UUID]tax.ReceiptMatch, error) {
	in, err := a.finance.ReceiptMatches(ctx, s, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]tax.ReceiptMatch, len(in))
	for id, m := range in {
		out[id] = tax.ReceiptMatch{Status: m.Status, PaidMethod: m.PaidMethod}
	}
	return out, nil
}

// taxClassifyConfig reads TAX_CLASSIFY_*: the LLM layer is off unless TAX_CLASSIFY_ENABLED=true
// (on by default in dev builds, where the fake model answers).
func taxClassifyConfig(getenv func(string) string, budgetUSD float64) tax.ClassifyConfig {
	enabled := devBuild
	switch strings.ToLower(strings.TrimSpace(getenv("TAX_CLASSIFY_ENABLED"))) {
	case "true", "1", "yes", "on":
		enabled = true
	case "false", "0", "no", "off":
		enabled = false
	}
	c := tax.ClassifyConfig{Enabled: enabled, Model: strings.TrimSpace(getenv("TAX_CLASSIFY_MODEL")),
		DailyBudgetUSD: budgetUSD}
	if n, err := strconv.Atoi(strings.TrimSpace(getenv("TAX_CLASSIFY_MAX_LINES_PER_DAY"))); err == nil && n > 0 {
		c.MaxLinesPerDay = n
	}
	return c
}

// taxOrderRefunds is tax.OrderRefundSource over shipments/port.Refunds: only returns with an
// order mail and a refund booking.
type taxOrderRefunds struct{ refunds shipport.Refunds }

func (a taxOrderRefunds) OrderRefunds(ctx context.Context, s scope.Scope, since time.Time) ([]tax.OrderRefund, error) {
	in, err := a.refunds.Refunds(ctx, s, since)
	if err != nil {
		return nil, err
	}
	var out []tax.OrderRefund
	for _, r := range in {
		if r.OrderExtractionID != nil && r.TransactionID != nil {
			out = append(out, tax.OrderRefund{OrderExtractionID: *r.OrderExtractionID, TransactionID: *r.TransactionID})
		}
	}
	return out, nil
}

var (
	_ tax.OrderRefundSource      = taxOrderRefunds{}
	_ tax.MailPurchaseSource     = taxMailPurchases{}
	_ tax.DocumentPurchaseSource = taxDocumentPurchases{}
	_ tax.BankOutflowSource      = taxOutflows{}
	_ tax.ReceiptMatchSource     = taxOutflows{}
)
