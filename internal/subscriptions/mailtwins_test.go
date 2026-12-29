package subscriptions

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Audit 2026-11 (#6): the invoice mail and the payment receipt mail of one charge are one point;
// two separate orders at one price stay two.
func TestMailInvoiceReceiptTwins(t *testing.T) {
	me := uuid.New()
	today := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	mk := func(kind string, date time.Time, ref string) mailport.Payable {
		d := date
		return mailport.Payable{ID: uuid.New(), OwnerID: me, Visibility: scope.Household, Kind: kind, Merchant: "Streamco AB",
			Total: decimal.RequireFromString("17.99"), Currency: "EUR", OccurredOn: &d, OrderRef: ref}
	}
	var pays []mailport.Payable
	for m := 1; m <= 8; m++ {
		inv := time.Date(2026, time.Month(m), 3, 0, 0, 0, 0, time.UTC)
		pays = append(pays, mk(mailport.PayableReceipt, inv.AddDate(0, 0, 4), ""), mk(mailport.PayableInvoice, inv, ""))
	}
	cands, _ := buildCandidates(me, nil, pays, today)
	if len(cands) != 1 {
		t.Fatalf("candidates = %d", len(cands))
	}
	if n := len(cands[0].Points); n != 8 {
		t.Errorf("points = %d, want one per charge", n)
	}
	for _, p := range cands[0].Points {
		if p.Date.Day() != 3 {
			t.Errorf("kept the later mail: %v", p.Date)
		}
	}
	a := mk(mailport.PayableReceipt, today, "")
	b := mk(mailport.PayableReceipt, today.AddDate(0, 0, 2), "")
	if mailTwin(a, b) {
		t.Error("two receipts without an order reference are two charges")
	}
	a.OrderRef, b.OrderRef = "A-1", "a-1"
	if !mailTwin(a, b) {
		t.Error("same order reference")
	}
	far := mk(mailport.PayableInvoice, today.AddDate(0, 0, 11), "")
	if mailTwin(a, far) {
		t.Error("eleven days apart")
	}
}
