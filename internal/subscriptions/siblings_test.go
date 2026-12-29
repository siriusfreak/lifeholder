package subscriptions

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestSiblingCharges: a usage bill split into amount bands and a mail series of the same merchant
// are siblings — while one of them charges, another's missing charge is no alarm (audit 2026-11);
// two merchants behind one payment processor are not.
func TestSiblingCharges(t *testing.T) {
	owner := uuid.New()
	at := func(s string) *time.Time { v := d(s); return &v }
	mailOld := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "mail:cloudhost", Merchant: "CloudHost",
		Cadence: Monthly, Amount: amt("2.50"), FirstCharge: at("2025-01-02"), LastCharge: at("2026-02-03")}
	bankBand := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "m:cloudhost@0412", Merchant: "CloudHost",
		Cadence: Monthly, Amount: amt("4.12"), FirstCharge: at("2026-06-01"), LastCharge: at("2026-11-01")}
	paypalA := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "via:paypal@2199", LastCharge: at("2026-03-01")}
	paypalB := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "via:paypal@0999", LastCharge: at("2026-11-02")}
	other := Subscription{ID: uuid.New(), OwnerID: uuid.New(), Status: StatusActive, DetectKey: "mail:cloudhost", Merchant: "CloudHost",
		LastCharge: at("2026-11-10")}
	s := siblingCharges([]Subscription{mailOld, bankBand, paypalA, paypalB, other}, owner)
	if last, ok := s.latest(mailOld); !ok || !last.Equal(*bankBand.LastCharge) {
		t.Errorf("mail series sibling: %v %v", last, ok)
	}
	if _, ok := s.latest(paypalA); ok {
		t.Error("two PayPal merchants are siblings")
	}
	// Two products of one merchant charged side by side: one stopping is news.
	storage := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "m:apfel@0299", Merchant: "Apfel",
		Cadence: Monthly, Amount: amt("2.99"), FirstCharge: at("2024-01-05"), LastCharge: at("2026-08-05")}
	music := Subscription{ID: uuid.New(), OwnerID: owner, Status: StatusActive, DetectKey: "m:apfel@1099", Merchant: "Apfel",
		Cadence: Monthly, Amount: amt("10.99"), FirstCharge: at("2024-03-10"), LastCharge: at("2026-11-10")}
	if _, ok := siblingCharges([]Subscription{storage, music}, owner).latest(storage); ok {
		t.Error("side-by-side products are siblings")
	}
}
