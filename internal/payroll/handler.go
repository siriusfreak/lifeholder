package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds of other modules payroll reacts to (their contracts; payroll imports neither module).
const (
	// DocumentExtractedKind: documents stored an extraction; subject = document.
	DocumentExtractedKind = "document.extracted"
	// DocumentUpdatedKind: a document's title or visibility changed; subject = document.
	DocumentUpdatedKind = "document.updated"
	// MailClassifiedKind: mail classified an email; subject = email, payload {"email_id", "kind"}.
	MailClassifiedKind = "mail.email_classified"
	// payslipNoticeClass is mail's classification of a payroll portal's "new document" mail.
	payslipNoticeClass = "payslip_notice"
)

// EventHandler is registered with the events dispatcher (events.NewDispatcher(..., handler)). It
// runs in the event owner's scope: an extracted document that reads like a payslip or certificate is
// queued for parsing, and a payslip_notice mail becomes a notice and a to-do.
type EventHandler struct {
	svc *Service
	db  ModuleDB
	ins Inserter
	now func() time.Time
}

var _ events.Handler = EventHandler{}

// Name implements events.Handler.
func (EventHandler) Name() string { return "payroll" }

// HandleEvent implements events.Handler.
func (h EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if run, household := salaryEvent(eventInfo{Kind: e.Kind, Household: e.Visibility == scope.Household,
		Payload: e.Payload}); run {
		return h.salary(ctx, e, household)
	}
	if e.Kind != DocumentExtractedKind && e.Kind != MailClassifiedKind && e.Kind != DocumentUpdatedKind {
		return nil
	}
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("dispatch has no scope", err)
	}
	if sc.UserID != e.OwnerID {
		return nil // only the owner's own documents and mail
	}
	switch e.Kind {
	case DocumentUpdatedKind:
		return h.payslipShared(ctx, sc, e.SubjectID)
	case DocumentExtractedKind:
		err := h.svc.RequestParse(ctx, sc, e.SubjectID)
		if errors.Is(err, ErrNotPayroll) || errors.Is(err, ErrNotOwner) || errors.Is(err, ErrDocumentNotFound) {
			return nil
		}
		return err
	default:
		var p struct {
			Kind string `json:"kind"`
		}
		if len(e.Payload) == 0 || json.Unmarshal(e.Payload, &p) != nil || p.Kind != payslipNoticeClass {
			return nil
		}
		return h.svc.NotePayslipNotice(ctx, sc, e.SubjectID, e.CreatedAt)
	}
}

// salary queues salary matching after a finance change: the event owner's run, or every member's
// for a shared booking or account.
func (h EventHandler) salary(ctx context.Context, e events.Event, household bool) error {
	if h.svc.bookings == nil || h.db == nil || h.ins == nil {
		return nil
	}
	at := h.now().Add(salaryDebounce)
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	if household {
		return queueSalaryForHousehold(ctx, h.db, h.ins, s, at)
	}
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return queueSalaryMatch(ctx, h.ins, tx, s, &at)
	})
}

// payslipShared queues the owner's matching run after a payslip document's visibility changed: the
// run shares the matches whose credit is on a shared account (DocumentDerived only unshares).
func (h EventHandler) payslipShared(ctx context.Context, sc scope.Scope, documentID uuid.UUID) error {
	if h.svc.bookings == nil || h.db == nil || h.ins == nil {
		return nil
	}
	at := h.now().Add(salaryDebounce)
	return h.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var has bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM payslips WHERE document_id = $1 AND owner_id = lh_user_id())`,
			documentID).Scan(&has); err != nil || !has {
			return err
		}
		return queueSalaryMatch(ctx, h.ins, tx, sc, &at)
	})
}

// DocumentDerived keeps payslips and certificates in step with their document (§9.1): main adds
// it to documents.Deps.Derived, so a visibility change or delete of the document updates them in
// the same transaction.
type DocumentDerived struct{}

// documentSubject is the documents module's subject kind.
const documentSubject = "document"

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != documentSubject {
		return nil
	}
	return setDerivedVisibility(ctx, tx, id, v)
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != documentSubject {
		return nil
	}
	return deleteDerived(ctx, tx, id)
}
