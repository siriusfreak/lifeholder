package server

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/finance"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Adapters of the deadlines feature (roadmap #1, #7): documents feed the documents → tasks sync
// and tax's prepayment dates; subscriptions, tax and open mail invoices feed the deadlines list. Each call runs in
// the caller's scope, so RLS decides what is read.

// taskDocumentSource is tasks.DocumentSource: the caller's own extracted documents, with the
// day each reached the household (db: the mail it came with, the Drive file's time).
type taskDocumentSource struct {
	docs *documents.Service
	db   scopedDB
}

// scopedDB runs a function in a member's scope (db.Pools.ScopedOnly()).
type scopedDB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

func (a taskDocumentSource) OwnDeadlineDocuments(ctx context.Context, s scope.Scope) ([]tasks.DeadlineDocument, error) {
	docs, err := a.docs.DeadlineDocuments(ctx, s, true)
	if err != nil {
		return nil, err
	}
	received, err := a.receivedAt(ctx, s, docs)
	if err != nil {
		return nil, err
	}
	claimed, err := a.claimed(ctx, s, docs)
	if err != nil {
		return nil, err
	}
	out := make([]tasks.DeadlineDocument, len(docs))
	for i, d := range docs {
		out[i] = toTaskDocument(d)
		if at, ok := received[d.ID]; ok {
			out[i].ReceivedAt = &at
		}
		out[i].Claimed = claimed[d.ID]
	}
	return out, nil
}

// claimed are the documents an applied energy letter covers (§9.71, utilities.ClaimedLetterSQL): their to-dos come
// from the supplier switch and the contract alerts, not from the generic document sync.
func (a taskDocumentSource) claimed(ctx context.Context, s scope.Scope, docs []documents.DeadlineDocument) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if a.db == nil || len(docs) == 0 {
		return out, nil
	}
	ids := make([]uuid.UUID, len(docs))
	for i, d := range docs {
		ids[i] = d.ID
	}
	err := a.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT document_id FROM utility_letters WHERE document_id = ANY($1)
			AND `+utilities.ClaimedLetterSQL, ids)
		if err != nil {
			return err
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		for _, id := range got {
			out[id] = true
		}
		return err
	})
	return out, err
}

// receivedAt is when the caller's gmail documents reached them: the earliest mail the attachment
// came with. A re-ingest re-creates documents, so their created_at says nothing about how old the
// news is (audit 2026-11: 15 to-dos for past trips). Drive gives no arrival time: a file moved into
// the watched folder or synced from a desktop keeps its old modified (and created) time, so a Drive
// document keeps its created_at rather than lose a fresh to-do.
func (a taskDocumentSource) receivedAt(ctx context.Context, s scope.Scope, docs []documents.DeadlineDocument) (map[uuid.UUID]time.Time, error) {
	out := map[uuid.UUID]time.Time{}
	var ids []uuid.UUID
	for _, d := range docs {
		if d.Source == documents.SourceGmail {
			ids = append(ids, d.ID)
		}
	}
	if a.db == nil || len(ids) == 0 {
		return out, nil
	}
	err := a.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT a.document_id, min(e.internal_at) FROM email_attachments a JOIN emails e ON e.id = a.email_id
				WHERE a.document_id = ANY($1) AND e.internal_at IS NOT NULL GROUP BY a.document_id`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var at time.Time
			if err := rows.Scan(&id, &at); err != nil {
				return err
			}
			if old, ok := out[id]; !ok || at.Before(old) {
				out[id] = at
			}
		}
		return rows.Err()
	})
	return out, err
}

func toTaskDocument(d documents.DeadlineDocument) tasks.DeadlineDocument {
	return tasks.DeadlineDocument{ID: d.ID, Visibility: d.Visibility, Source: string(d.Source), Title: d.Title,
		DocType: d.DocType, Issuer: d.Issuer, Date: d.Date, Deadline: d.Deadline, ActionRequired: d.ActionRequired,
		Text: d.Text, CreatedAt: d.CreatedAt}
}

// PrepaymentNotices implements tax.PrepaymentSource: the Vorauszahlungsbescheide visible to the
// caller (the tax module announces only the shared ones).
func (a taxDocumentSource) PrepaymentNotices(ctx context.Context, s scope.Scope) ([]tax.PrepaymentNotice, error) {
	docs, err := a.docs.DeadlineDocuments(ctx, s, false)
	if err != nil {
		return nil, err
	}
	var out []tax.PrepaymentNotice
	for _, d := range docs {
		years, ok := tasks.PrepaymentYears(toTaskDocument(d))
		if !ok {
			continue
		}
		out = append(out, tax.PrepaymentNotice{DocumentID: d.ID, Visibility: d.Visibility, IssuedOn: d.Date, Years: years})
	}
	return out, nil
}

// subscriptionDeadlines is a tasks.UpcomingSource: the Kündigung dates of the subscriptions the
// caller sees (suggestions and cancelled ones aside). get is late-bound: tasks is wired first.
type subscriptionDeadlines struct{ get func() *subscriptions.Service }

func (a subscriptionDeadlines) Upcoming(ctx context.Context, s scope.Scope, from, to time.Time) ([]tasks.Upcoming, error) {
	svc := a.get()
	if svc == nil {
		return nil, nil
	}
	subs, err := svc.List(ctx, s, subscriptions.ListFilter{Status: subscriptions.StatusActive})
	if err != nil {
		return nil, err
	}
	var out []tasks.Upcoming
	for _, x := range subs {
		// A Kündigung already sent needs no deadline any more.
		if x.CancelBy == nil || x.AnyTime || x.CancelSentOn != nil || x.CancelBy.Before(from) || x.CancelBy.After(to) {
			continue
		}
		out = append(out, tasks.Upcoming{Category: tasks.CatSubscription, Kind: "cancel_by", Label: x.Name, Due: *x.CancelBy,
			SourceKind: subscriptions.SubjectSubscription, SourceID: x.ID, OwnerID: x.OwnerID, Visibility: x.Visibility})
	}
	return out, nil
}

// taxDeadlines is a tasks.UpcomingSource: the deadlines of the open tax years (the filing or
// advisor deadline, §39a of the running year) and the voluntary-return horizon of earlier years
// not marked filed (VZ this year-4 .. last year, stored open or not stored at all), the set tax
// announces once they are near. Tax deadlines are the household's: no owner (the API shows them
// as shared, not as the partner's), whoever opened the year.
type taxDeadlines struct{ get func() *tax.Service }

func (a taxDeadlines) Upcoming(ctx context.Context, s scope.Scope, from, to time.Time) ([]tasks.Upcoming, error) {
	svc := a.get()
	if svc == nil {
		return nil, nil
	}
	years, err := svc.ListYears(ctx, s)
	if err != nil {
		return nil, err
	}
	return taxUpcoming(years, svc.DeadlineRules(ctx, s), from, to), nil
}

// taxUpcoming lists the tax deadlines due in [from, to] for the stored years (visible to the caller),
// by the household's deadline rules (nil: the installation default).
func taxUpcoming(years []tax.Year, rules region.DeadlineRules, from, to time.Time) []tasks.Upcoming {
	stored := map[int]tax.Year{}
	for _, y := range years {
		stored[y.Year] = y
	}
	var out []tasks.Upcoming
	add := func(y int, d tax.Deadline) {
		if d.Due.Before(from) || d.Due.After(to) {
			return
		}
		u := tasks.Upcoming{Category: tasks.CatTax, Kind: string(d.Kind), Due: d.Due, Year: y, Visibility: scope.Household}
		if st, ok := stored[y]; ok {
			u.SourceKind, u.SourceID, u.Visibility = tax.SubjectYear, st.ID, st.Visibility
		}
		out = append(out, u)
	}
	for _, y := range years {
		if y.Status != tax.StatusOpen {
			continue
		}
		for _, d := range tax.DeadlinesWith(y.Year, rules) {
			if (d.Kind == tax.DeadlineFiling && !y.WithAdvisor) || (d.Kind == tax.DeadlineAdvisor && y.WithAdvisor) {
				add(y.Year, d)
			}
		}
		for _, d := range tax.MoreDeadlinesWith(y.Year, rules) {
			if d.Kind == tax.DeadlineLStErm && y.Year == from.Year() {
				add(y.Year, d)
			}
		}
	}
	for vz := from.Year() - 4; vz < from.Year(); vz++ {
		if st, ok := stored[vz]; ok && st.Status != tax.StatusOpen {
			continue // filed (or later): nothing left to do by the horizon
		}
		for _, d := range tax.DeadlinesWith(vz, rules) {
			if d.Kind == tax.DeadlineVoluntary {
				add(vz, d)
			}
		}
	}
	return out
}

// invoiceDeadlines is a tasks.UpcomingSource: the caller's own mail invoices awaiting payment
// (the receipt matcher's listing, finance's ForecastReader.OpenInvoices) with a due date the mail
// states. An invoice the matcher already made its «pay by» to-do for is left to that to-do (it is
// on the list itself, and one the owner deleted stays gone); so this lists the invoices collected
// by direct debit (no to-do: they pay themselves, kind debit_on) and the ones the matcher has not
// seen yet (kind pay_by). An invoice matched to a payment is no longer awaiting and drops out; a
// direct debit drops out once its day has passed (the list starts today).
//
// Only a stated due date counts: the forecast assumes a 30-day term for an invoice without one,
// good enough for a balance, but a reminder on a guessed day would be noise (the matcher's to-dos
// need a stated date too). Documents are left out: the tasks module plans those from the document's
// own deadline. The deadline is private to its owner: merchant and amount come from their mail
// (§9.11), whatever the extraction's visibility. get is late-bound: tasks is wired before finance.
type invoiceDeadlines struct{ get func() finport.ForecastReader }

func (a invoiceDeadlines) Upcoming(ctx context.Context, s scope.Scope, from, to time.Time) ([]tasks.Upcoming, error) {
	src := a.get()
	if src == nil {
		return nil, nil
	}
	invs, err := src.OpenInvoices(ctx, s)
	if err != nil {
		return nil, err
	}
	return invoiceUpcoming(invs, s.UserID, from, to), nil
}

// invoiceUpcoming lists the open mail invoices of owner due in [from, to] that no to-do stands for.
func invoiceUpcoming(invs []finport.OpenInvoice, owner uuid.UUID, from, to time.Time) []tasks.Upcoming {
	var out []tasks.Upcoming
	for _, inv := range invs {
		if inv.Document || inv.PayByTask || inv.DueOn == nil || !inv.Amount.IsPositive() {
			continue
		}
		due := time.Date(inv.DueOn.Year(), inv.DueOn.Month(), inv.DueOn.Day(), 0, 0, 0, 0, time.UTC)
		if due.Before(from) || due.After(to) {
			continue
		}
		kind := "pay_by"
		if inv.DirectDebit {
			kind = "debit_on"
		}
		out = append(out, tasks.Upcoming{Category: tasks.CatInvoice, Kind: kind, Label: strings.TrimSpace(inv.Merchant),
			Due: due, SourceKind: finance.SubjectExtraction, SourceID: inv.ExtractionID, OwnerID: owner,
			Visibility: scope.Private})
	}
	return out
}

var (
	_ tasks.DocumentSource = taskDocumentSource{}
	_ tax.PrepaymentSource = taxDocumentSource{}
	_ tasks.UpcomingSource = subscriptionDeadlines{}
	_ tasks.UpcomingSource = taxDeadlines{}
	_ tasks.UpcomingSource = invoiceDeadlines{}
)
