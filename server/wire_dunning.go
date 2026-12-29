package server

import (
	"context"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/dunning"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireDunning builds «Mahnungen» (§9.42):
//   - docs: the caller's own documents that may be dunning letters (documents.Service.DunningDocuments)
//     and their receipts/invoices (PaymentDocuments) as original invoices;
//   - mail: the caller's own dunning mails (mail/port.DunningMail; mail stays private, §9.11) and own
//     mail invoices, receipts and orders (mail/port.Payables) as original invoices;
//   - subs: the contracts register (customer and contract numbers);
//   - bookings: finance/port.Bookings (the payment);
//   - tasks: to-dos (tasks/port Creator + Closer), so notify and the ICS feeds pick them up.
//
// Its component registers Module.EventHandler() with the dispatcher.
func wireDunning(d wireDeps, docs *documents.Service, dm mailport.DunningMail, payables mailport.Payables,
	subs *subscriptions.Service, bookings finport.Bookings, tasks dunning.Tasks) (*dunning.Module, error) {
	deps := dunning.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings, Tasks: tasks,
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Regions: d.Regions,
		Law: regimes.FromPacks[dunninglaw.Law](d.Packs)}
	if docs != nil {
		deps.Documents = dunningDocuments{docs: docs}
	}
	if dm != nil {
		deps.Mail = dunningMail{mail: dm, loc: d.Loc}
	}
	deps.Invoices = dunningInvoices{docs: docs, payables: payables}
	if subs != nil {
		deps.Contracts = dunningContracts{subs: subs}
	}
	return dunning.New(deps)
}

type dunningDocuments struct{ docs *documents.Service }

func (a dunningDocuments) DunningDocuments(ctx context.Context, s scope.Scope) ([]dunning.SourceText, error) {
	ds, err := a.docs.DunningDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]dunning.SourceText, 0, len(ds))
	for _, x := range ds {
		received := x.CreatedAt
		out = append(out, dunning.SourceText{ID: x.ID, Subject: x.Title, Text: x.Text, Issuer: x.Issuer, Date: x.Date,
			Received: &received, Total: x.Total, Deadline: x.Deadline})
	}
	return out, nil
}

type dunningMail struct {
	mail mailport.DunningMail
	loc  *time.Location
}

func (a dunningMail) DunningMails(ctx context.Context, s scope.Scope, since time.Time) ([]dunning.SourceText, error) {
	ms, err := a.mail.DunningMails(ctx, s, since)
	if err != nil {
		return nil, err
	}
	out := make([]dunning.SourceText, 0, len(ms))
	for _, m := range ms {
		at := m.ReceivedAt.In(a.loc)
		day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
		out = append(out, dunning.SourceText{ID: m.EmailID, Subject: m.Subject, Text: m.Text, Issuer: m.FromName,
			Received: &day, DocumentIDs: m.DocumentIDs})
	}
	return out, nil
}

// dunningInvoices are the caller's own receipts and invoices — documents and mail extractions, the
// sources of finance's receipt matching — as the original claims a letter may be about.
type dunningInvoices struct {
	docs     *documents.Service
	payables mailport.Payables
}

func (a dunningInvoices) Invoices(ctx context.Context, s scope.Scope) ([]dunning.Invoice, error) {
	var out []dunning.Invoice
	if a.docs != nil {
		ds, err := a.docs.PaymentDocuments(ctx, s, documents.PaymentFilter{OwnOnly: true, Facts: true})
		if err != nil {
			return nil, err
		}
		for _, x := range ds {
			out = append(out, dunning.Invoice{Kind: dunning.InvoiceDocument, ID: x.ID, Title: x.Title, Issuer: x.Issuer,
				Date: x.Date, Total: x.Total, Refs: x.Refs, AccountRefs: x.AccountRefs})
		}
	}
	if a.payables != nil {
		ps, err := a.payables.Payables(ctx, s, mailport.PayableFilter{OwnOnly: true,
			Kinds: []string{mailport.PayableInvoice, mailport.PayableReceipt, mailport.PayableOrder}})
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			inv := dunning.Invoice{Kind: dunning.InvoiceMail, ID: p.ID, Title: p.Merchant, Issuer: p.Merchant, Date: p.Date(),
				Total: p.Total}
			if p.OrderRef != "" {
				inv.Refs = []string{normalizeRef(p.OrderRef)}
			}
			out = append(out, inv)
		}
	}
	return out, nil
}

func normalizeRef(s string) string {
	return strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(s), " ", ""))
}

type dunningContracts struct{ subs *subscriptions.Service }

func (a dunningContracts) Contracts(ctx context.Context, s scope.Scope) ([]dunning.Contract, error) {
	l, err := a.subs.Contracts(ctx, s, subscriptions.ContractFilter{Scope: subscriptions.ListAll})
	if err != nil {
		return nil, err
	}
	out := make([]dunning.Contract, 0, len(l.Items))
	for _, x := range l.Items {
		name := x.Display
		if name == "" {
			name = x.Name
		}
		out = append(out, dunning.Contract{ID: x.ID, Name: name, Merchant: x.Merchant, ContractNumber: x.ContractNumber,
			CustomerNumber: x.CustomerNumber, CreditorID: x.CreditorID})
	}
	return out, nil
}

var (
	_ dunning.Documents = dunningDocuments{}
	_ dunning.Mail      = dunningMail{}
	_ dunning.Invoices  = dunningInvoices{}
	_ dunning.Contracts = dunningContracts{}
)
