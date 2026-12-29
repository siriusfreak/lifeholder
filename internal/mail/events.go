package mail

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Event kinds this module publishes. The module namespace is "mail." (module.Set enforces it), so
// the kinds the architecture calls email.received, email.classified, receipt.extracted,
// offer.extracted and google.needs_reauth are published as mail.email_received, ... below.
// Payloads carry ids and enums only, never subjects, addresses or amounts (§9.2).
const (
	KindEmailReceived     = "mail.email_received"
	KindEmailClassified   = "mail.email_classified"
	KindEmailUpdated      = "mail.email_updated"
	KindReceiptExtracted  = "mail.receipt_extracted"
	KindOrderExtracted    = "mail.order_extracted"
	KindOfferExtracted    = "mail.offer_extracted"
	KindInvoiceExtracted  = "mail.invoice_extracted"
	KindExtractionUpdated = "mail.extraction_updated"
	KindGoogleLinked      = "mail.google_linked"
	KindGoogleNeedsReauth = "mail.google_needs_reauth"
	KindGoogleUnlinked    = "mail.google_disconnected"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindEmailReceived, SubjectKind: SubjectEmail, Description: "a Gmail message was stored (private)"},
		{Kind: KindEmailClassified, SubjectKind: SubjectEmail, Description: "an email got its kind; payload {email_id, kind}"},
		{Kind: KindEmailUpdated, SubjectKind: SubjectEmail, Description: "an email was marked done or relabelled"},
		{Kind: KindReceiptExtracted, SubjectKind: SubjectExtraction, Description: "a receipt was extracted from mail"},
		{Kind: KindOrderExtracted, SubjectKind: SubjectExtraction, Description: "an order was extracted from mail"},
		{Kind: KindOfferExtracted, SubjectKind: SubjectExtraction, Description: "an offer or discount was extracted from mail"},
		{Kind: KindInvoiceExtracted, SubjectKind: SubjectExtraction, Description: "an invoice was extracted from mail"},
		{Kind: KindExtractionUpdated, SubjectKind: SubjectExtraction, Description: "a mail extraction was shared or unshared"},
		{Kind: KindGoogleLinked, SubjectKind: SubjectGoogleAccount, Description: "a Google account was linked or got more scopes"},
		{Kind: KindGoogleNeedsReauth, SubjectKind: SubjectGoogleAccount, Description: "Google revoked the grant (invalid_grant)"},
		{Kind: KindGoogleUnlinked, SubjectKind: SubjectGoogleAccount, Description: "a Google account was disconnected and its mail purged"},
	}
}

// extractedKind maps an extraction kind to its event kind.
func extractedKind(k ExtractionKind) string {
	switch k {
	case ExtractReceipt:
		return KindReceiptExtracted
	case ExtractOrder:
		return KindOrderExtracted
	case ExtractOffer:
		return KindOfferExtracted
	default:
		return KindInvoiceExtracted
	}
}

// publish emits one event; payload must hold ids/enums only.
func publish(ctx context.Context, pub events.Publisher, tx pgx.Tx, kind, subjectKind string, subject uuid.UUID,
	s scope.Scope, v scope.Visibility, origin string, payload map[string]string) error {
	var raw json.RawMessage
	if len(payload) > 0 {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return pub.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subjectKind, SubjectID: subject,
		OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: v, Origin: origin, Payload: raw})
}
