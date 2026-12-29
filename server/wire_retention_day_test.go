package server

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/receivables"
)

// A deposit repaid without a payment day counts from the household day of its last change: a change
// at 00:30 in Berlin is on that day, not on the UTC day before.
func TestDepositSettledOnHouseholdDay(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	changed := time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC) // 00:30 on the 16th in Berlin
	got := depositSettledOn(receivables.Receivable{UpdatedAt: changed}, berlin)
	if want := time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC); got == nil || !got.Equal(want) {
		t.Fatalf("settled on %v, want %v", got, want)
	}
	paid := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	if got := depositSettledOn(receivables.Receivable{UpdatedAt: changed, PaidOn: &paid}, berlin); got != &paid {
		t.Fatalf("settled on %v, want the payment day %v", got, paid)
	}
}
