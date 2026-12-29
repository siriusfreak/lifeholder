package tax

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds of other modules the purchase register follows (their contracts; ids only cross).
const (
	evMailReceipt         = "mail.receipt_extracted"
	evMailInvoice         = "mail.invoice_extracted"
	evMailOrder           = "mail.order_extracted"
	evMailExtraction      = "mail.extraction_updated"
	evFinanceImported     = "finance.transaction_imported"
	evFinanceCategorized  = "finance.transaction_categorized"
	evFinanceRenamed      = "finance.transaction_renamed"
	evFinanceReceipt      = "finance.receipt_matched"
	evFinanceDocument     = "finance.document_matched"
	evShipmentPurchase    = "shipment.purchase_updated"
	evShipmentReturn      = "shipment.return_updated"
	evShipmentRefund      = "shipment.refund_received"
	evDocumentExtracted   = "document.extracted"
	evDocumentUpdated     = "document.updated"
	evDocumentDeleted     = "document.deleted"
	evSubscriptionNew     = "subscription.detected"
	evSubscriptionUpdated = "subscription.updated"
	evSubscriptionPrice   = "subscription.price_changed"
	evPayrollCertificate  = "payroll.certificate_imported"
	evPayrollPayslip      = "payroll.payslip_imported"
	// The calendar's imported workday evidence changed the classified days (§9.73): R010/R011 and
	// the Pauschalen read them.
	evCalendarImported = "calendar.workdays_imported"
	// The person corrected a day (the workday review, plan_workdays §9.80).
	evCalendarCorrected = "calendar.workday_updated"
	// A security was classified (fund type, plan_fund_type §9.84) or got a price: R025 and the
	// capital figures read them.
	evInvestInstrument = "invest.instrument_updated"
)

// maxFollowDepth: events this deep are not followed (cuts tax.item_changed → finance → … loops).
const maxFollowDepth = 2

// EventHandler queues register refreshes when a source changes (spec §6.2). It only inserts jobs
// (unique, debounced), always for the owner of the changed record: a booking's change never
// queues the spouse's refresh (it cannot know the spouse's private links; the nightly run and
// finance.receipt_matched cover them).
type EventHandler struct {
	db      DB
	ins     JobClient
	sources Sources
	now     func() time.Time
	logger  *slog.Logger
}

var _ events.Handler = (*EventHandler)(nil)

// NewEventHandler builds the handler.
func NewEventHandler(db DB, ins JobClient, src Sources, now func() time.Time, logger *slog.Logger) *EventHandler {
	if now == nil {
		now = time.Now
	}
	return &EventHandler{db: db, ins: ins, sources: src, now: now, logger: logger}
}

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "tax" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if e.Depth >= maxFollowDepth {
		return nil
	}
	owner := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	now := h.now()
	switch e.Kind {
	case evMailReceipt, evMailInvoice, evMailOrder, evMailExtraction, evFinanceReceipt:
		return h.refresh(ctx, owner, h.mailYears(ctx, owner, e.SubjectID, now), true)
	case evFinanceImported, evFinanceCategorized, evFinanceRenamed:
		target, years := h.bookingYears(ctx, owner, e.SubjectID, now)
		return h.refresh(ctx, target, years, true)
	case evDocumentExtracted, evDocumentUpdated, evFinanceDocument:
		return h.refresh(ctx, owner, h.documentYears(ctx, owner, e.SubjectID, now), true)
	case evDocumentDeleted, evSubscriptionNew, evSubscriptionUpdated, evSubscriptionPrice,
		evShipmentPurchase, evShipmentReturn, evShipmentRefund: // an order's delivery day, a return refunded

		return h.refresh(ctx, owner, []int{now.Year(), now.Year() - 1}, true)
	case evPayrollCertificate, evPayrollPayslip:
		return h.refresh(ctx, owner, []int{now.Year(), now.Year() - 1}, false)
	case evCalendarImported, evCalendarCorrected, evInvestInstrument:
		return h.evaluateSoon(ctx, owner, []int{now.Year(), now.Year() - 1})
	}
	return nil
}

// evaluateSoon queues the evaluation of the owner's open years after a short debounce
// (queueEvaluation): an evaluation that already ran does not swallow it, one working queues the
// follow-up.
func (h *EventHandler) evaluateSoon(ctx context.Context, s scope.Scope, years []int) error {
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		allowed, err := refreshYears(ctx, tx, h.now())
		if err != nil {
			return err
		}
		for _, y := range years {
			if !slices.Contains(allowed, y) {
				continue
			}
			yr, _, err := ensureYear(ctx, tx, s, y)
			if err != nil {
				return err
			}
			if err := queueEvaluation(ctx, h.ins, tx, s, yr, refreshDebounce, h.now(), false); err != nil {
				return err
			}
		}
		return nil
	})
}

// around adds the neighbouring year near New Year: the payment may fall on the other side.
func around(t time.Time) []int {
	ys := []int{t.Year()}
	switch {
	case t.Month() == time.January:
		ys = append(ys, t.Year()-1)
	case t.Month() == time.December:
		ys = append(ys, t.Year()+1)
	}
	return ys
}

func (h *EventHandler) mailYears(ctx context.Context, s scope.Scope, id uuid.UUID, now time.Time) []int {
	if h.sources.MailPurchases != nil {
		ms, err := h.sources.MailPurchases.MailPurchases(ctx, s, MailPurchaseFilter{IDs: []uuid.UUID{id}})
		if err == nil && len(ms) == 1 && ms[0].Date != nil {
			ys := around(*ms[0].Date)
			if d := ms[0].DeliveredOn; d != nil {
				ys = append(ys, d.Year())
			}
			return ys
		}
	}
	return []int{now.Year()}
}

// bookingYears finds the booking's owner (the account owner, whoever published the event) and year.
func (h *EventHandler) bookingYears(ctx context.Context, s scope.Scope, id uuid.UUID, now time.Time) (scope.Scope, []int) {
	if h.sources.Outflows != nil {
		os, err := h.sources.Outflows.Outflows(ctx, s, OutflowFilter{IDs: []uuid.UUID{id}, WithInflows: true})
		if err == nil && len(os) == 1 {
			return scope.Scope{UserID: os[0].OwnerID, HouseholdID: s.HouseholdID}, around(os[0].BookingDate)
		}
	}
	return s, []int{now.Year()}
}

func (h *EventHandler) documentYears(ctx context.Context, s scope.Scope, id uuid.UUID, now time.Time) []int {
	if h.sources.DocPurchases != nil {
		ds, err := h.sources.DocPurchases.DocumentPurchases(ctx, s, time.Time{}, time.Time{}, []uuid.UUID{id})
		if err == nil && len(ds) == 1 && ds[0].IssuedOn != nil {
			return around(*ds[0].IssuedOn)
		}
	}
	return []int{now.Year()}
}

// refresh queues the owner's debounced refresh (or only the evaluation) for the years that are
// supported and within [history_start.year, now.year].
func (h *EventHandler) refresh(ctx context.Context, s scope.Scope, years []int, register bool) error {
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		allowed, err := refreshYears(ctx, tx, h.now())
		if err != nil {
			return err
		}
		done := map[int]bool{}
		for _, y := range years {
			if done[y] || !slices.Contains(allowed, y) {
				continue
			}
			done[y] = true
			if register {
				if err := queueRefresh(ctx, h.ins, tx, s, y, refreshDebounce, h.now()); err != nil {
					return err
				}
				continue
			}
			yr, _, err := ensureYear(ctx, tx, s, y)
			if err != nil {
				return err
			}
			if err := queueEvaluation(ctx, h.ins, tx, s, yr, 0, h.now(), false); err != nil {
				return err
			}
		}
		return nil
	})
}
