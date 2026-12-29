package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/cases"
	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/prices"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireCases builds «Дела» (Vorgänge, §9.44): documents (case references, dates), bookings and order
// mails for the suggestions, tasks for the case's to-dos; items resolve through the refs registry in
// the viewer's scope (late-bound). Its component adds cases.DocumentDerived{} to documents and
// cases.TransactionDerived{} to finance, so items follow their record's visibility and deletion.
func wireCases(d wireDeps, docs *documents.Service, bookings finport.Bookings, payables mailport.Payables,
	tasks cases.Tasks, refsOf func() *refs.Registry) (*cases.Module, error) {
	return cases.New(cases.Deps{DB: d.Pools.ScopedOnly(), Publisher: d.Publisher, Refs: lazyRefs(refsOf),
		Sources: cases.Sources{Documents: caseDocuments{docs: docs}, Bookings: bookings, Payables: payables},
		Tasks:   tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Regions: d.Regions})
}

// caseDocuments is cases.Documents over documents.Service.
type caseDocuments struct{ docs *documents.Service }

func (a caseDocuments) CaseDocuments(ctx context.Context, s scope.Scope) ([]cases.SourceDocument, error) {
	ds, err := a.docs.CaseDocuments(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]cases.SourceDocument, len(ds))
	for i, d := range ds {
		out[i] = cases.SourceDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Title: d.Title, Issuer: d.Issuer,
			DocType: d.DocType, Date: d.Date, CreatedAt: d.CreatedAt, Superseded: d.Superseded}
		for _, r := range d.Refs {
			out[i].Refs = append(out[i].Refs, cases.DocRef{Kind: r.Kind, Value: r.Value, Display: r.Display})
		}
	}
	return out, nil
}

func (a caseDocuments) DocumentDate(ctx context.Context, s scope.Scope, id uuid.UUID) (*time.Time, error) {
	d, err := a.docs.Get(ctx, s, id)
	if err != nil {
		return nil, err
	}
	if d.DocumentDate != nil {
		return d.DocumentDate, nil
	}
	c := time.Date(d.CreatedAt.Year(), d.CreatedAt.Month(), d.CreatedAt.Day(), 0, 0, 0, 0, time.UTC)
	return &c, nil
}

// wirePrices builds the price history (§9.44) over mail receipts/orders (mail/port.Payables) and the
// visible receipt and invoice documents with line items; finance's payment categories sort them into the
// everyday basket and «Прочее».
func wirePrices(d wireDeps, docs *documents.Service, payables mailport.Payables,
	payments finport.PaymentCategories) (*prices.Module, error) {
	if docs == nil {
		return nil, errors.New("prices: documents are required")
	}
	return prices.New(prices.Deps{Mail: payables, Documents: priceDocuments{docs: docs}, Payments: payments,
		Clock: clockFunc(d.Now), Logger: d.Logger})
}

// priceDocuments is prices.Documents over documents.Service.ItemDocuments.
type priceDocuments struct{ docs *documents.Service }

func (a priceDocuments) ItemDocuments(ctx context.Context, s scope.Scope, since time.Time) ([]prices.SourceDocument, error) {
	ds, err := a.docs.ItemDocuments(ctx, s, since)
	if err != nil {
		return nil, err
	}
	out := make([]prices.SourceDocument, len(ds))
	for i, d := range ds {
		day := d.CreatedAt
		if d.IssuedOn != nil {
			day = *d.IssuedOn
		}
		out[i] = prices.SourceDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Issuer: d.Issuer,
			Day: time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC), Currency: d.Currency}
		for _, l := range d.Items {
			out[i].Lines = append(out[i].Lines, prices.SourceLine{Desc: l.Desc, Qty: l.Qty, Amount: l.Amount, Net: l.Net,
				VATRate: l.VATRate})
		}
	}
	return out, nil
}

// caseLinks is documents.CaseLinks over cases.Service: documents_plan_meta puts a document into a
// case and takes it out in the plan's transaction, with the case page's rules.
type caseLinks struct{ svc *cases.Service }

// caseErr gives a cases error the documents meaning the plan reports.
func caseErr(err error) error {
	switch {
	case errors.Is(err, cases.ErrNotFound):
		return fmt.Errorf("%w: case", documents.ErrNotFound)
	case errors.Is(err, cases.ErrInvalid):
		return fmt.Errorf("%w: %w", documents.ErrInvalid, err)
	case errors.Is(err, cases.ErrForbidden):
		return documents.ErrForbidden
	}
	return err
}

func (a caseLinks) DocumentInCase(ctx context.Context, tx pgx.Tx, s scope.Scope, caseID, docID uuid.UUID) (bool, error) {
	ok, err := a.svc.DocumentInCase(ctx, tx, s, caseID, docID)
	return ok, caseErr(err)
}

func (a caseLinks) LinkDocument(ctx context.Context, tx pgx.Tx, s scope.Scope, caseID, docID uuid.UUID, e documents.CaseEntry) error {
	in := cases.DocumentEntry{Note: e.Note, Origin: e.Origin}
	if e.OccurredOn != "" {
		d, err := time.Parse(time.DateOnly, e.OccurredOn)
		if err != nil {
			return fmt.Errorf("%w: case entry day", documents.ErrInvalid)
		}
		in.OccurredOn = &d
	}
	return caseErr(a.svc.LinkDocument(ctx, tx, s, caseID, docID, in))
}

func (a caseLinks) UnlinkDocument(ctx context.Context, tx pgx.Tx, s scope.Scope, caseID, docID uuid.UUID) (documents.CaseEntry, bool, error) {
	e, ok, err := a.svc.UnlinkDocument(ctx, tx, s, caseID, docID)
	if err != nil || !ok {
		return documents.CaseEntry{}, ok, caseErr(err)
	}
	out := documents.CaseEntry{Note: e.Note, Origin: e.Origin}
	if e.OccurredOn != nil {
		out.OccurredOn = e.OccurredOn.Format(time.DateOnly)
	}
	return out, true, nil
}

func (a caseLinks) CaseVisibility(ctx context.Context, tx pgx.Tx, caseID uuid.UUID) (scope.Visibility, error) {
	v, err := a.svc.CaseVisibility(ctx, tx, caseID)
	return v, caseErr(err)
}

var (
	_ cases.Documents     = caseDocuments{}
	_ prices.Documents    = priceDocuments{}
	_ documents.CaseLinks = caseLinks{}
)
