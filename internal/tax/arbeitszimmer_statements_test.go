package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// Fixtures of the statement and tenancy tests: a flat (monthly 1000) and a garage of another
// landlord, both in the rent module.
type azFix struct {
	flat, garage HousingLease
}

func newAZFix() azFix {
	return azFix{
		flat: HousingLease{ID: uuid.New(), Title: "Wohnung", LandlordIBAN: "DE02100100100006820101",
			Rents: []HousingRent{{From: day(2024, 1, 1), Monthly: dec("1000")}}},
		garage: HousingLease{ID: uuid.New(), Title: "Stellplatz", LandlordIBAN: "DE02100100100006820202",
			Rents: []HousingRent{{From: day(2024, 1, 1), Monthly: dec("80")}}},
	}
}

func (f azFix) pay(l HousingLease, d time.Time, amount string) Outflow {
	return Outflow{ID: uuid.New(), BookingDate: d, Amount: dec(amount), Currency: "EUR", CounterpartyIBAN: l.LandlordIBAN,
		Purpose: "Zahlung"}
}

func stmtOf(l HousingLease, recv time.Time, balance string) HousingStatement {
	return HousingStatement{ID: uuid.New(), LeaseID: &l.ID, Title: "BK", ReceivedOn: &recv, Balance: ptr(dec(balance))}
}

func lineBy(lines []AZLine, id uuid.UUID) (AZLine, bool) {
	for _, l := range lines {
		if l.SourceID == id {
			return l, true
		}
	}
	return AZLine{}, false
}

// A statement received in November and paid in January counts once, in the year it was paid.
func TestAZStatementPaidNextYear(t *testing.T) {
	f := newAZFix()
	st := stmtOf(f.flat, day(2025, 11, 20), "200")
	pay := f.pay(f.flat, day(2026, 1, 15), "-200")
	h := Housing{Leases: []HousingLease{f.flat}, Statements: []HousingStatement{st}}
	lines25 := azCollect(2025, []Outflow{pay}, h, nil, nil)
	if len(lines25) != 0 {
		t.Fatalf("2025 counted a statement paid in 2026: %+v", lines25)
	}
	lines26 := azCollect(2026, []Outflow{pay}, h, nil, nil)
	if l, ok := lineBy(lines26, pay.ID); !ok || !l.Default || l.Kind != AZKindNebenkosten || l.Date.Year() != 2026 {
		t.Fatalf("2026 payment %+v", lines26)
	}
	if _, ok := lineBy(lines26, st.ID); ok {
		t.Error("the statement counted next to its payment")
	}
}

// A payment booked before the receipt was filed, or four months after it, still explains the
// statement; one without a found payment is left out by default.
func TestAZStatementPaymentWindow(t *testing.T) {
	f := newAZFix()
	early := stmtOf(f.flat, day(2025, 5, 10), "120")
	late := stmtOf(f.flat, day(2025, 3, 1), "75")
	none := stmtOf(f.flat, day(2025, 9, 1), "33")
	pEarly := f.pay(f.flat, day(2025, 4, 28), "-120")
	pLate := f.pay(f.flat, day(2025, 7, 10), "-75")
	h := Housing{Leases: []HousingLease{f.flat}, Statements: []HousingStatement{early, late, none}}
	lines := azCollect(2025, []Outflow{pEarly, pLate}, h, nil, nil)
	for _, p := range []Outflow{pEarly, pLate} {
		if l, ok := lineBy(lines, p.ID); !ok || !l.Default || l.Kind != AZKindNebenkosten {
			t.Errorf("payment %+v", l)
		}
	}
	for _, st := range []HousingStatement{early, late} {
		if _, ok := lineBy(lines, st.ID); ok {
			t.Errorf("statement %s counted next to its payment", st.ReceivedOn)
		}
	}
	if l, ok := lineBy(lines, none.ID); !ok || l.Default || l.Reason != AZReasonUnpaid {
		t.Errorf("unpaid statement %+v", l)
	}
}

// A Guthaben netted against the next rent and a Nachzahlung debited with it are already in the
// rent booking: the statement line is shown as set_off and not counted on top.
func TestAZStatementSetOff(t *testing.T) {
	f := newAZFix()
	guthaben := stmtOf(f.flat, day(2025, 5, 20), "-50")
	nach := stmtOf(f.flat, day(2025, 8, 20), "600")
	june := f.pay(f.flat, day(2025, 6, 1), "-950")
	sept := f.pay(f.flat, day(2025, 9, 1), "-1600")
	var outs []Outflow
	for _, m := range []time.Month{1, 2, 3, 4, 5, 7, 8, 10, 11, 12} {
		outs = append(outs, f.pay(f.flat, day(2025, m, 1), "-1000"))
	}
	outs = append(outs, june, sept)
	h := Housing{Leases: []HousingLease{f.flat}, Statements: []HousingStatement{guthaben, nach}}
	lines := azCollect(2025, outs, h, nil, nil)
	for _, st := range []HousingStatement{guthaben, nach} {
		if l, ok := lineBy(lines, st.ID); !ok || l.Default || l.Reason != AZReasonSetOff {
			t.Errorf("statement %s: %+v", st.Balance, l)
		}
	}
	// 1600 > 1.5 × 1000 would be a one-off; the statement explains it.
	if l, _ := lineBy(lines, sept.ID); !l.Default || l.Kind != AZKindRent {
		t.Errorf("rent with Nachzahlung %+v", l)
	}
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, readySetup(period(1, 12, "10", "50")), homeYear(15, 2), lines)
	// (10 × 1000 + 950 + 1600) × 0.2 = 2510
	eqDec(t, "actual", e.Actual, "2510")
}

// One booking explains one statement: two statements of the same balance need two payments.
func TestAZStatementOneBookingEach(t *testing.T) {
	f := newAZFix()
	bk := stmtOf(f.flat, day(2025, 4, 1), "150")
	hk := stmtOf(f.flat, day(2025, 4, 3), "150.50")
	p1 := f.pay(f.flat, day(2025, 4, 20), "-150")
	h := Housing{Leases: []HousingLease{f.flat}, Statements: []HousingStatement{bk, hk}}
	lines := azCollect(2025, []Outflow{p1}, h, nil, nil)
	if _, ok := lineBy(lines, bk.ID); ok {
		t.Error("the first statement was not matched")
	}
	if l, ok := lineBy(lines, hk.ID); !ok || l.Reason != AZReasonUnpaid {
		t.Errorf("the second statement shares the booking: %+v", l)
	}
}

// The share of a jointly rented flat applies to its statements too.
func TestAZStatementShared(t *testing.T) {
	f := newAZFix()
	st := stmtOf(f.flat, day(2025, 9, 1), "40")
	var outs []Outflow
	for m := time.January; m <= time.December; m++ {
		o := f.pay(f.flat, day(2025, m, 1), "-1000")
		o.Shared = true
		outs = append(outs, o)
	}
	lines := azCollect(2025, outs, Housing{Leases: []HousingLease{f.flat}, Statements: []HousingStatement{st}}, nil, nil)
	if l, ok := lineBy(lines, st.ID); !ok || !l.Shared {
		t.Errorf("statement of the joint flat %+v", l)
	}
}

// Once a period names its tenancy, a garage's rent and statement are left out by default, and a
// statement of the old flat paid after the move counts by the old flat's ratio.
func TestAZLinkedLeases(t *testing.T) {
	f := newAZFix()
	newFlat := HousingLease{ID: uuid.New(), Title: "Neue Wohnung", LandlordIBAN: "DE02100100100006820303",
		Rents: []HousingRent{{From: day(2025, 7, 1), Monthly: dec("1500")}}}
	gRent := f.pay(f.garage, day(2025, 3, 1), "-80")
	gStmt := stmtOf(f.garage, day(2025, 4, 1), "12")
	oldStmt := stmtOf(f.flat, day(2025, 9, 10), "300")
	oldPay := f.pay(f.flat, day(2025, 9, 30), "-300")
	oldRent := f.pay(f.flat, day(2025, 3, 1), "-1000")
	oldAfter := f.pay(f.flat, day(2025, 7, 1), "-1000") // a double month's rent after the move
	newRent := f.pay(newFlat, day(2025, 8, 1), "-1500")
	h := Housing{Leases: []HousingLease{f.flat, f.garage, newFlat}, Statements: []HousingStatement{gStmt, oldStmt}}
	s := readySetup(period(1, 6, "12", "60"), period(7, 12, "10", "80"))
	s.Periods[0].LeaseID, s.Periods[1].LeaseID = &f.flat.ID, &newFlat.ID
	lines := azCollect(2025, []Outflow{gRent, oldPay, oldRent, oldAfter, newRent}, h, nil, s.LinkedLeases())
	if l, _ := lineBy(lines, gRent.ID); l.Default || l.Reason != AZReasonOtherLease {
		t.Errorf("garage rent %+v", l)
	}
	if l, ok := lineBy(lines, gStmt.ID); !ok || l.Default || l.Reason != AZReasonOtherLease {
		t.Errorf("garage statement %+v", l)
	}
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, s, homeYear(15, 2), lines)
	var got int
	for _, l := range e.Lines {
		switch l.SourceID {
		case oldPay.ID:
			got++
			if l.Period != 0 || !l.Deductible.Equal(dec("60")) {
				t.Errorf("old flat's Nachzahlung after the move: period %d, %s", l.Period, l.Deductible)
			}
		case oldAfter.ID:
			got++
			if l.Period != -1 {
				t.Errorf("old flat's rent after the move counted in period %d", l.Period)
			}
		}
	}
	if got != 2 {
		t.Fatalf("lines %+v", e.Lines)
	}
	// 1000 × 0.2 + 300 × 0.2 + 1500 × 0.125 = 200 + 60 + 187.50
	eqDec(t, "actual", e.Actual, "447.50")
}

// A large inflow from the landlord without a deposit word (a returned Kaution) is a one-off.
func TestAZLandlordInflowOneOff(t *testing.T) {
	f := newAZFix()
	back := f.pay(f.flat, day(2025, 6, 15), "3000")
	back.Purpose = "Rückzahlung Wohnung"
	lines := azCollect(2025, []Outflow{f.pay(f.flat, day(2025, 5, 1), "-1000"), back},
		Housing{Leases: []HousingLease{f.flat}}, nil, nil)
	if l, _ := lineBy(lines, back.ID); l.Default || l.Reason != AZReasonOneOff {
		t.Errorf("returned deposit %+v", l)
	}
}

// In a move the shared month goes to the tenancy with more of its days: no overlap.
func TestAZSuggestPeriodsMove(t *testing.T) {
	mk := func(start, end *time.Time) HousingLease {
		return HousingLease{ID: uuid.New(), StartOn: start, EndOn: end}
	}
	for _, tc := range []struct {
		name             string
		oldEnd, newStart time.Time
		oldTo, newFrom   int
	}{
		{"new from mid-month", day(2025, 3, 31), day(2025, 3, 15), 3, 4},
		{"old ends early", day(2025, 3, 5), day(2025, 3, 1), 2, 3},
	} {
		got := azSuggestPeriods(2025, Housing{Leases: []HousingLease{
			mk(ptr(day(2020, 1, 1)), &tc.oldEnd), mk(&tc.newStart, nil)}})
		if len(got) != 2 || got[0].FromMonth != 1 || got[0].ToMonth != tc.oldTo || got[1].FromMonth != tc.newFrom ||
			got[1].ToMonth != 12 {
			t.Errorf("%s: %+v", tc.name, got)
		}
		s := readySetup(got...)
		for i := range s.Periods {
			s.Periods[i].RoomM2, s.Periods[i].FlatM2 = dec("10"), dec("50")
		}
		if err := s.Validate(); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
