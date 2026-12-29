package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// A Basisrente paid by standing order Jan–Oct of the running year (the fixture's today is in
// November): the register counts the ten bookings and expects two more by 31.12., which the
// Basisrente room subtracts (synthetic insurer and amounts).
func TestInsuranceRefreshRuerupStandingOrder(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	year := f.svc.clock.Now().Year()
	for m := time.January; m <= time.October; m++ {
		f.src.out = append(f.src.out, Outflow{ID: uuid.New(), OwnerID: a.UserID, AccountKind: AccountBank,
			BookingDate: day(year, m, 1), Amount: dec("-250"), Currency: "EUR", Name: "Beispiel Lebensversicherung AG",
			CreditorID: "DE77ZZZ00000000001", MandateRef: "BR-1", Purpose: "Basisrente Beitrag"})
	}
	f.refreshIns(t, a, year)
	var rue *InsuranceView
	for _, v := range f.views(t, a, year) {
		if v.Type == InsRuerup {
			rue = &v
		}
	}
	if rue == nil || rue.Year == nil || rue.Year.BookingsCount != 10 || rue.Year.AmountSource != "bookings" ||
		!rue.Year.AmountEUR.Equal(dec("2500")) || rue.Year.EstimatedEUR == nil || !rue.Year.EstimatedEUR.Equal(dec("3000")) {
		t.Fatalf("policy %+v", rue)
	}
	// A past year's register expects nothing more.
	for m := time.January; m <= time.October; m++ {
		f.src.out = append(f.src.out, Outflow{ID: uuid.New(), OwnerID: a.UserID, AccountKind: AccountBank,
			BookingDate: day(year-1, m, 1), Amount: dec("-250"), Currency: "EUR", Name: "Beispiel Lebensversicherung AG",
			CreditorID: "DE77ZZZ00000000001", MandateRef: "BR-1", Purpose: "Basisrente Beitrag"})
	}
	f.refreshIns(t, a, year-1)
	for _, v := range f.views(t, a, year-1) {
		if v.Type == InsRuerup && (v.Year == nil || v.Year.EstimatedEUR != nil) {
			t.Errorf("past year %+v", v.Year)
		}
	}
}
