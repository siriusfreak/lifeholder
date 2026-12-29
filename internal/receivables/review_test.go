package receivables

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// An earlier flat's contract that ended before the Kaution was paid is not its move-out (the
// expected date would fall before the payment).
func TestMoveOutIgnoresEarlierTenancy(t *testing.T) {
	old := RentContract{ID: uuid.New(), Name: "Alte Wohnung", Merchant: "Wohnbau Nord", Ends: dayp("2025-01-31")}
	r := Receivable{Kind: port.KindDeposit, Counterparty: "Hausverwaltung Schmidt", OriginOn: dayp("2025-09-01")}
	if mo, _, cid := moveOut(r, []RentContract{old}, nil, day("2026-11-21")); mo != nil || cid != nil {
		t.Fatalf("old contract used: %v %v", mo, cid)
	}
	// Named, too: still not before the payment.
	r.Counterparty = "Wohnbau Nord"
	if mo, _, _ := moveOut(r, []RentContract{old}, nil, day("2026-11-21")); mo != nil {
		t.Fatalf("named old contract used: %v", mo)
	}
	// Set on the receivable: the contract stays linked, its end does not date the Kaution.
	r.ContractID = &old.ID
	if mo, _, cid := moveOut(r, []RentContract{old}, nil, day("2026-11-21")); mo != nil || cid == nil {
		t.Fatalf("explicit old contract: %v %v", mo, cid)
	}
}

// With the amount unknown, a credit of the payer alone does not settle: the salary of the employer
// a reimbursement is due from, a ticket refund of the railway.
func TestMatchUnknownAmount(t *testing.T) {
	created := day("2026-11-01")
	reimb := Receivable{ID: uuid.New(), Kind: port.KindReimbursement, Status: StatusOpen, Counterparty: "Acme Software GmbH",
		Currency: "EUR", CreatedAt: created}
	salary := credit("ACME SOFTWARE GMBH", "", "Gehalt 11/2026", "2026-11-27", "3412.55")
	if v := matchAll(matchInput{Receivables: []Receivable{reimb}, Credits: []finport.Booking{salary}})[reimb.ID]; v.Paid || len(v.Credits) != 0 {
		t.Fatalf("salary settled the reimbursement: %+v", v)
	}
	travel := credit("ACME SOFTWARE GMBH", "", "Reisekostenerstattung Oktober", "2026-11-28", "182.40")
	if v := matchAll(matchInput{Receivables: []Receivable{reimb}, Credits: []finport.Booking{salary, travel}})[reimb.ID]; !v.Paid || v.Credits[0] != travel.ID {
		t.Fatalf("reimbursement: %+v", v)
	}

	for _, cp := range []string{"DB Vertrieb", "DB Fernverkehr"} {
		rail := Receivable{ID: uuid.New(), Kind: port.KindRailComp, Status: StatusClaimed, Counterparty: cp, Currency: "EUR",
			CreatedAt: created, OriginOn: dayp("2026-11-19")}
		refund := credit("DB Vertrieb GmbH", "", "Erstattung Auftrag 123456 Storno", "2026-11-22", "59.90")
		if v := matchAll(matchInput{Receivables: []Receivable{rail}, Credits: []finport.Booking{refund}})[rail.ID]; v.Paid {
			t.Fatalf("%s: ticket refund settled the compensation: %+v", cp, v)
		}
	}
	// The claim's own wording settles even when the payer's name differs from the one recorded.
	rail := Receivable{ID: uuid.New(), Kind: port.KindRailComp, Status: StatusClaimed, Counterparty: "Deutsche Bahn",
		Currency: "EUR", CreatedAt: created, OriginOn: dayp("2026-11-19")}
	comp := credit("DB Fernverkehr AG", "", "Fahrgastrechte 4711", "2026-12-10", "14.98")
	if v := matchAll(matchInput{Receivables: []Receivable{rail}, Credits: []finport.Booking{comp}})[rail.ID]; !v.Paid {
		t.Fatalf("compensation: %+v", v)
	}
}

// A credit explained in another finance story (a share of a dinner) is no repayment of a loan.
func TestMatchSkipsOtherStories(t *testing.T) {
	maxIBAN := "DE89370400440532013000"
	loan := Receivable{ID: uuid.New(), Kind: port.KindLoanToPerson, Status: StatusOpen, Counterparty: "Max Weber",
		CounterpartyIBAN: maxIBAN, Amount: decp("300"), Currency: "EUR", OriginOn: dayp("2026-10-01"), CreatedAt: day("2026-10-01")}
	share := credit("Max Weber", maxIBAN, "Essen", "2026-10-10", "30")
	v := matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{share},
		InStory: map[uuid.UUID]bool{share.ID: true}})[loan.ID]
	if len(v.Credits) != 0 || !v.Received.IsZero() {
		t.Fatalf("dinner share counted: %+v", v)
	}
	// In the story of the loan itself it counts.
	v = matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{share},
		InStory: map[uuid.UUID]bool{share.ID: true}, Story: map[uuid.UUID][]uuid.UUID{loan.ID: {share.ID}}})[loan.ID]
	if len(v.Credits) != 1 || !v.Received.Equal(dec("30")) {
		t.Fatalf("own story credit: %+v", v)
	}
}

// One old rent contract of an earlier flat must not fail the run.
func TestCheckWithEarlierContract(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a := f.hh.A
	f.bookings.add(a, finport.Booking{BookingDate: day("2025-09-01"), Amount: dec("-2400"), Name: "Immobilien Krause",
		Purpose: "Mietkaution Wohnung 2. OG", CounterpartyIBAN: "DE02120300000000202051"})
	f.contracts.list = []RentContract{{ID: uuid.New(), Name: "Alte Wohnung", Merchant: "Wohnbau Nord", Ends: dayp("2025-01-31")}}
	if res := f.check(t, a); res.Proposed != 1 {
		t.Fatalf("run %+v", res)
	}
	l, err := f.svc.List(context.Background(), a, ListFilter{})
	if err != nil || len(l.Items) != 1 || l.Items[0].ExpectedBy != nil {
		t.Fatalf("list %v %+v", err, l)
	}
}

// A settlement older than the usual booking window keeps the receivable paid.
func TestOldSettlementStaysPaid(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	iban := "DE02120300000000202051"
	f.bookings.add(a, finport.Booking{BookingDate: day("2022-01-10"), Amount: dec("-2400"), Name: "Immobilien Krause",
		Purpose: "Mietkaution", CounterpartyIBAN: iban})
	back := f.bookings.add(a, finport.Booking{BookingDate: day("2022-03-15"), Amount: dec("2400"), Name: "Immobilien Krause",
		Purpose: "Rueckzahlung Kaution", CounterpartyIBAN: iban})
	if res := f.check(t, a); res.Proposed != 1 {
		t.Fatalf("run %+v", res)
	}
	l, _ := f.svc.List(ctx, a, ListFilter{})
	k := l.Items[0]
	if _, err := f.svc.SetStatus(ctx, a, k.ID, ActionConfirm, nil); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, k.ID); got.Status != StatusPaid {
		t.Fatalf("not paid %+v", got)
	}
	f.clock.Set(at("2027-03-20"))
	if res := f.check(t, a); res.Reopened != 0 {
		t.Fatalf("reopened %+v", res)
	}
	got, err := f.svc.Get(ctx, a, k.ID)
	if err != nil || got.Status != StatusPaid || !got.Received.Equal(dec("2400")) || len(got.Settling()) != 1 ||
		got.Settling()[0].TransactionID != back.ID || !got.Settling()[0].Seen {
		t.Fatalf("after the window moved %v %+v", err, got)
	}
	// Still editable (its outgoing booking is older than the window).
	in := Input{Kind: got.Kind, Title: got.Title, Counterparty: got.Counterparty, CounterpartyIBAN: got.CounterpartyIBAN,
		Amount: got.Amount, OriginOn: got.OriginOn, ClaimDeadline: got.ClaimDeadline, Note: "alt", Shared: false}
	if o := got.OriginTx(); o != uuid.Nil {
		in.OriginTx = &o
	}
	if _, err := f.svc.Update(ctx, a, k.ID, in); err != nil {
		t.Fatalf("update: %v", err)
	}
}

// Editing keeps a deadline set by hand; a default one follows the new dates.
func TestUpdateClaimDeadline(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	amt := dec("100")
	hand := day("2027-01-31")
	r, err := f.svc.Create(ctx, a, Input{Kind: port.KindBonus, Counterparty: "Bank X", Amount: &amt, ClaimDeadline: &hand})
	if err != nil {
		t.Fatal(err)
	}
	in := Input{Kind: r.Kind, Title: r.Title, Counterparty: r.Counterparty, Amount: r.Amount, ClaimDeadline: r.ClaimDeadline,
		Note: "Neukundenbonus"}
	got, err := f.svc.Update(ctx, a, r.ID, in)
	if err != nil || got.ClaimDeadline == nil || !got.ClaimDeadline.Equal(hand) {
		t.Fatalf("hand-set deadline %v %+v", err, got.ClaimDeadline)
	}

	due := day("2026-12-01")
	loan, err := f.svc.Create(ctx, a, Input{Kind: port.KindLoanToPerson, Counterparty: "Anna", Amount: &amt, ExpectedBy: &due})
	if err != nil || loan.ClaimDeadline == nil || loan.ClaimDeadline.Format(time.DateOnly) != "2029-12-31" {
		t.Fatalf("loan %v %+v", err, loan.ClaimDeadline)
	}
	later := day("2027-02-01")
	got, err = f.svc.Update(ctx, a, loan.ID, Input{Kind: loan.Kind, Counterparty: "Anna", Amount: &amt, ExpectedBy: &later,
		ClaimDeadline: loan.ClaimDeadline})
	if err != nil || got.ClaimDeadline == nil || got.ClaimDeadline.Format(time.DateOnly) != "2030-12-31" {
		t.Fatalf("default deadline %v %+v", err, got.ClaimDeadline)
	}
}
