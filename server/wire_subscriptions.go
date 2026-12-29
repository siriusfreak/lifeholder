package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/calendar"
	"github.com/siriusfreak/lifeholder/internal/documents"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireSubscriptions builds the subscriptions module:
//   - bookings: finance/port.Bookings (bookings with the receipts the matcher linked); required;
//   - payables, mail: mail/port.Payables and mail/port.SubscriptionMail (receipts without a
//     booking, subscription news in the caller's own mailbox);
//   - docs: documents read for the terms extraction (subscriptionDocumentReader);
//   - tasks: to-dos for deadlines and anomalies (tasks/port Creator + Closer);
//   - proposer: «Lifeholder» calendar reminders as calendar.create_event proposals (late-bound).
//
// Its component registers Module.EventHandler() with the dispatcher (finance.* and mail.* events),
// gives documents subscriptions.DocumentDerived as derived rows, and hands Module.Service() to tax
// as subscriptions/port.TaxReader.
func wireSubscriptions(d wireDeps, bookings finport.Bookings, payables mailport.Payables, mail mailport.SubscriptionMail,
	docs subscriptions.DocumentReader, tasks subscriptions.Tasks, proposer *lateProposer) (*subscriptions.Module, error) {
	deps := subscriptions.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings,
		Payables: payables, Mail: mail, Documents: docs, Tasks: tasks, Calendar: calendarProposer{p: proposer},
		Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger, Planner: d.Planner,
		Law: regimes.FromPacks[contractlaw.Law](d.Packs)}
	if ex := d.OptionalExtractor(); ex != nil {
		deps.Extractor = ex
	}
	return subscriptions.New(deps)
}

// calendarProposer is subscriptions.CalendarProposer: a calendar.create_event proposal (origin
// rule: lifeholder's automation), which the person approves before anything reaches Google.
type calendarProposer struct{ p *lateProposer }

func (a calendarProposer) ProposeCalendarEvent(ctx context.Context, s scope.Scope, e subscriptions.CalendarEvent) (uuid.UUID, error) {
	params, err := json.Marshal(calendar.CreateEventParams{Title: e.Title, Date: e.Date.Format(time.DateOnly),
		Description: e.Description})
	if err != nil {
		return uuid.Nil, err
	}
	p, err := a.p.Propose(ctx, s, actions.NewProposal{Kind: calendar.ActionCreateEvent, Params: params, Origin: actions.OriginRule})
	return p.ID, err
}

// WithdrawCalendarEvent rejects the proposal while it is still pending; one the person already
// approved, rejected or that ran (or that is gone) is left as it is.
func (a calendarProposer) WithdrawCalendarEvent(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	p, err := a.p.get()
	if err != nil {
		return err
	}
	_, err = p.Reject(ctx, s, id)
	if errors.Is(err, actions.ErrConflict) || errors.Is(err, actions.ErrNotFound) {
		return nil
	}
	return err
}

// subscriptionDocumentReader is subscriptions.DocumentReader: title and full_text of a document.
type subscriptionDocumentReader struct{ docs *documents.Service }

func (a subscriptionDocumentReader) Document(ctx context.Context, s scope.Scope, id uuid.UUID) (subscriptions.SourceDocument, error) {
	d, err := a.docs.Get(ctx, s, id)
	if errors.Is(err, documents.ErrNotFound) {
		return subscriptions.SourceDocument{}, fmt.Errorf("%w: %w", subscriptions.ErrDocumentNotFound, err)
	}
	if err != nil {
		return subscriptions.SourceDocument{}, err
	}
	out := subscriptions.SourceDocument{ID: d.ID, OwnerID: d.OwnerID, Visibility: d.Visibility, Title: d.Title}
	if len(d.Extracted) > 0 {
		var x struct {
			FullText string `json:"full_text"`
		}
		if err := json.Unmarshal(d.Extracted, &x); err != nil {
			return subscriptions.SourceDocument{}, fmt.Errorf("documents: extraction of %s: %w", id, err)
		}
		out.Text = x.FullText
	}
	return out, nil
}

// taxSubscriptions is tax.SubscriptionSource over subscriptions/port.TaxReader.
type taxSubscriptions struct{ subs subport.TaxReader }

func (a taxSubscriptions) TaxSubscriptions(ctx context.Context, s scope.Scope, year int) ([]tax.SubscriptionTax, error) {
	in, err := a.subs.TaxSubscriptions(ctx, s, year)
	if err != nil {
		return nil, err
	}
	out := make([]tax.SubscriptionTax, 0, len(in))
	for _, x := range in {
		ev := make([]tax.EvidenceKey, 0, len(x.TransactionIDs))
		for _, id := range x.TransactionIDs {
			ev = append(ev, tax.EvidenceKey{Kind: "transaction", ID: id})
		}
		charges := make([]tax.SubscriptionCharge, 0, len(x.ChargeList))
		for _, c := range x.ChargeList {
			charges = append(charges, tax.SubscriptionCharge{On: c.On, Amount: c.Amount})
		}
		out = append(out, tax.SubscriptionTax{ID: x.ID, UserID: x.OwnerID, Name: x.Name, Kind: x.Kind,
			PeriodMonths: x.PeriodMonths, Monthly: x.Monthly, ChargeList: charges,
			Category: x.Category, ExtractionIDs: x.ExtractionIDs, Share: x.Share,
			Paid: x.Paid, Deductible: x.Deductible, Estimated: x.Estimated, Charges: x.Charges, LastPaid: x.LastPaid,
			Evidence: ev, Visibility: x.Visibility})
	}
	return out, nil
}

// taxInsuranceSubs is tax.InsuranceSubscriptionSource over subscriptions/port.InsuranceReader.
type taxInsuranceSubs struct{ subs subport.InsuranceReader }

func (a taxInsuranceSubs) InsuranceSubscriptions(ctx context.Context, s scope.Scope, year int) ([]tax.InsuranceSubscription, error) {
	in, err := a.subs.InsuranceSubscriptions(ctx, s, year)
	if err != nil {
		return nil, err
	}
	out := make([]tax.InsuranceSubscription, 0, len(in))
	for _, x := range in {
		out = append(out, tax.InsuranceSubscription{ID: x.ID, OwnerID: x.OwnerID, Visibility: x.Visibility, Name: x.Name,
			Merchant: x.Merchant, CreditorID: x.CreditorID, MandateRef: x.MandateRef, Amount: x.Amount, Cadence: x.Cadence,
			Active: x.Active, TaxKind: x.TaxKind, TransactionIDs: x.TransactionIDs, ExtractionIDs: x.ExtractionIDs,
			TermsDocumentID: x.TermsDocumentID})
	}
	return out, nil
}

// InsuranceContracts is tax.InsuranceContractSource over the contracts register's insurances.
func (a taxInsuranceSubs) InsuranceContracts(ctx context.Context, s scope.Scope) ([]tax.InsuranceContract, error) {
	in, err := a.subs.InsuranceContracts(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]tax.InsuranceContract, 0, len(in))
	for _, c := range in {
		out = append(out, tax.InsuranceContract{ID: c.ID, OwnerID: c.OwnerID, Insurer: c.Insurer,
			ContractNumber: c.ContractNumber, Start: c.Start})
	}
	return out, nil
}

var (
	_ tax.InsuranceContractSource     = taxInsuranceSubs{}
	_ tax.InsuranceSubscriptionSource = taxInsuranceSubs{}
	_ subscriptions.CalendarProposer  = calendarProposer{}
	_ subscriptions.DocumentReader    = subscriptionDocumentReader{}
	_ tax.SubscriptionSource          = taxSubscriptions{}
)
