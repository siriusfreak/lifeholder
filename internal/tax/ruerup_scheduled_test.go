package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func rueBooking(day, amount string) wantBooking {
	d, _ := time.Parse(time.DateOnly, day)
	return wantBooking{InsuranceBooking: InsuranceBooking{SubjectKind: memberTransaction, SubjectID: uuid.New(),
		AmountEUR: dec(amount)}, date: d}
}

func monthlyBookings(year, from, to int, amount string) []wantBooking {
	var out []wantBooking
	for m := from; m <= to; m++ {
		out = append(out, rueBooking(time.Date(year, time.Month(m), 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), amount))
	}
	return out
}

// A Basisrente paid by standing order: the months after the last booking up to December are still
// due in the running year (synthetic amounts).
func TestScheduledRest(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	jan := monthlyBookings(2026, 1, 10, "500") // Jan–Oct paid, Nov and Dec to come
	if got := scheduledRest(jan, nil, 2026, now); !got.Equal(dec("1000")) {
		t.Errorf("monthly pattern %s", got)
	}
	// The linked subscription knows the cadence and the current amount.
	sub := &InsuranceSubscription{Active: true, Cadence: "monthly", Amount: dec("600")}
	if got := scheduledRest(jan[9:], sub, 2026, now); !got.Equal(dec("1200")) {
		t.Errorf("subscription %s", got)
	}
	// An active flag with no booking since January is stale: nothing past is projected as due.
	if got := scheduledRest(jan[:1], sub, 2026, now); !got.IsZero() {
		t.Errorf("stale subscription %s", got)
	}
	sub.Active = false
	if got := scheduledRest(jan[9:], sub, 2026, now); !got.IsZero() {
		t.Errorf("ended subscription %s", got)
	}
	// An Ultimo order the bank books on the 30th or, after a weekend, on the 2nd: still monthly,
	// and the December 2025 booking of the January charge counts as January.
	ult := []wantBooking{rueBooking("2025-12-30", "500"), rueBooking("2026-01-30", "500"), rueBooking("2026-03-02", "500"),
		rueBooking("2026-03-30", "500"), rueBooking("2026-04-30", "500"), rueBooking("2026-06-01", "500"),
		rueBooking("2026-06-30", "500"), rueBooking("2026-07-30", "500"), rueBooking("2026-08-31", "500"),
		rueBooking("2026-09-30", "500"), rueBooking("2026-11-02", "500")}
	if got := scheduledRest(ult, nil, 2026, now); !got.Equal(dec("500")) {
		t.Errorf("ultimo %s", got) // Jan–Nov due months booked, December to come
	}
	// Quarterly: Jan, Apr, Jul, Oct paid — nothing left in the year.
	q := []wantBooking{rueBooking("2026-01-15", "1500"), rueBooking("2026-04-15", "1500"), rueBooking("2026-07-15", "1500")}
	if got := scheduledRest(q, nil, 2026, now); !got.Equal(dec("1500")) {
		t.Errorf("quarterly %s", got) // October still due (not booked yet)
	}
	q = append(q, rueBooking("2026-10-15", "1500"))
	if got := scheduledRest(q, nil, 2026, now); !got.IsZero() {
		t.Errorf("quarterly complete %s", got)
	}
	// No pattern: one-off payments, unequal amounts, a stopped order, or a past year.
	for name, bs := range map[string][]wantBooking{
		"two":     monthlyBookings(2026, 9, 10, "500"),
		"unequal": {rueBooking("2026-08-01", "500"), rueBooking("2026-09-01", "700"), rueBooking("2026-10-01", "500")},
		"first":   {rueBooking("2026-08-01", "2000"), rueBooking("2026-09-01", "500"), rueBooking("2026-10-01", "500")},
		"stopped": monthlyBookings(2026, 1, 6, "500"),
	} {
		if got := scheduledRest(bs, nil, 2026, now); !got.IsZero() {
			t.Errorf("%s: %s", name, got)
		}
	}
	if got := scheduledRest(jan, nil, 2025, now); !got.IsZero() {
		t.Errorf("past year %s", got)
	}
	// Evidence-only bookings (counted on another policy) are not the policy's payments.
	ev := monthlyBookings(2026, 1, 10, "500")
	for i := range ev {
		ev[i].EvidenceOnly = true
	}
	if got := scheduledRest(ev, nil, 2026, now); !got.IsZero() {
		t.Errorf("evidence %s", got)
	}
}

// The room subtracts what the standing order still pays: 6,000 € a month, payslips Jan–Oct (GRV
// 13,392 for the year), a Basisrente of 500 € a month booked Jan–Oct (5,000 counted) and two more
// months due: 30,826 − 13,392 − 5,000 − 1,000 = 11,434.
func TestRuerupRoomCountsStandingOrder(t *testing.T) {
	s := single(withWages(snapshot(2026), payslipWages(ownerID, "6000", repeat("558", 10)...)))
	pol := uuid.New()
	s.Items = append(s.Items, Item{ID: uuid.New(), Category: CatRuerup, Amount: dec("5000"), DeductibleShare: decimal.NewFromInt(1),
		Status: ItemConfirmed, PersonUserID: uid(ownerID), Visibility: scope.Household, InsuranceID: &pol})
	est := dec("6000")
	y := &InsuranceYear{InsuranceID: pol, Year: 2026, PaidBookingsEUR: ptrDec("5000"), BookingsCount: 10, EstimatedEUR: &est}
	y.ResolveAmount()
	s.Facts.Insurances = []InsuranceView{{Insurance: Insurance{ID: pol, OwnerID: ownerID, Visibility: scope.Household,
		Insurer: "Beispiel Leben", Name: "Basisrente", Type: InsRuerup, Status: InsuranceConfirmed}, Year: y}}
	c := NewRuleContext(s)
	r := c.RuerupRoom()
	if !r.Room.Equal(dec("11434")) || !r.Scheduled.Equal(dec("1000")) || !r.Ruerup.Equal(dec("6000")) {
		t.Fatalf("%+v", r)
	}
	if tr := toolRuerupRoom(c, displayNames(s.Persons)); tr.Scheduled != "1000.00" || tr.Room != "11434.00" {
		t.Errorf("tool %+v", tr)
	}
	ds := ruleRuerup(c)
	if len(ds) != 1 || ds[0].Params["room_eur"] != "11434.00" {
		t.Errorf("R030 %+v", ds)
	}
	// A policy whose item is not confirmed counts no bookings, so no rest either.
	s.Items[0].Status = ItemSuggested
	if r := NewRuleContext(s).RuerupRoom(); !r.Scheduled.IsZero() {
		t.Errorf("suggested %+v", r)
	}
	s.Items[0].Status = ItemConfirmed
	// A manual amount or a certificate replaces the bookings: no rest is added on top.
	y.ManualEUR = ptrDec("6000")
	y.ResolveAmount()
	if r := NewRuleContext(s).RuerupRoom(); !r.Scheduled.IsZero() {
		t.Errorf("manual %+v", r)
	}
}

func ptrDec(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}
