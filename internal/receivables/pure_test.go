package receivables

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	derent "github.com/siriusfreak/lifeholder/packs/de/regimes/rent"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dayp(s string) *time.Time { t := day(s); return &t }

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal { v := dec(s); return &v }

func TestClaimDeadlines(t *testing.T) {
	cases := []struct {
		name                    string
		kind                    string
		origin, event, expected *time.Time
		want                    string
	}{
		// Fahrgastrechte: three months after the trip; 19.02.2027 is a Friday.
		{"rail", port.KindRailComp, dayp("2026-11-19"), nil, nil, "2027-02-19"},
		// The day three months later is a Sunday: the next working day (§193 BGB).
		{"rail weekend", port.KindRailComp, dayp("2026-11-21"), nil, nil, "2027-02-22"},
		// The month is shorter: the last day of it (§188 Abs. 3 BGB).
		{"rail short month", port.KindRailComp, dayp("2026-11-30"), nil, nil, "2027-03-01"},
		// EU 261: three years from the end of the trip's year; 31.12.2029 is a Monday.
		{"flight", port.KindFlightComp, dayp("2026-07-10"), nil, nil, "2029-12-31"},
		// Kaution: due six months after the move-out, then three years from that year's end.
		{"deposit", port.KindDeposit, dayp("2022-01-01"), dayp("2026-08-31"), nil, "2030-12-31"},
		{"loan", port.KindLoanToPerson, nil, nil, dayp("2026-12-01"), "2029-12-31"},
	}
	for _, c := range cases {
		got := claimDeadline(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, c.kind, c.origin, c.event, c.expected)
		if got == nil || got.Format(time.DateOnly) != c.want {
			t.Errorf("%s: %v, want %s", c.name, got, c.want)
		}
	}
	if claimDeadline(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, port.KindRailComp, nil, nil, nil) != nil ||
		claimDeadline(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, port.KindDeposit, nil, nil, nil) != nil ||
		claimDeadline(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, port.KindOther, nil, nil, nil) != nil {
		t.Error("deadline without a day")
	}
	if got, ok := depositExpected(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, day("2026-03-31")); !ok || got.Format(time.DateOnly) != "2026-09-30" {
		t.Errorf("deposit expected %s", got)
	}
}

func TestTripKind(t *testing.T) {
	cases := map[string]string{
		"ICE 1234 Berlin Hbf → München Hbf": port.KindRailComp,
		"Zug nach Hamburg":                  port.KindRailComp,
		"Поезд в Лейпциг":                   port.KindRailComp,
		"Flug nach Lissabon":                port.KindFlightComp,
		"LH 1234 BER → MUC":                 port.KindFlightComp,
		"✈ Barcelona":                       port.KindFlightComp,
		"Рейс в Ереван":                     port.KindFlightComp,
		"Umzug":                             "",
		"Bahnhof abholen":                   "",
		"Zahnarzt":                          "",
		"IC Meeting room 4":                 "",
	}
	for s, want := range cases {
		got, ok := tripKind(s)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q, want %q", s, got, want)
		}
	}
}

const landlordIBAN = "DE89370400440532013000"

func rentBookings(owner uuid.UUID, first time.Time, months int, amount string) []finport.Booking {
	var out []finport.Booking
	for i := range months {
		out = append(out, finport.Booking{ID: uuid.New(), OwnerID: owner, AccountID: uuid.New(), BookingDate: first.AddDate(0, i, 0),
			Amount: dec(amount).Neg(), Currency: "EUR", Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN,
			CategoryKey: rentCategory})
	}
	return out
}

func TestDetectDeposits(t *testing.T) {
	owner := uuid.New()
	rent := rentBookings(owner, day("2025-02-01"), 10, "1000")
	kaution := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2025-01-10"), Amount: dec("-2500"),
		Currency: "EUR", Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN}
	// A later Nebenkosten-Nachzahlung to the same IBAN is not the Kaution (outside the window).
	nachzahlung := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2025-09-10"), Amount: dec("-1800"),
		Currency: "EUR", Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN}
	// A Kaution to a separate Kautionskonto, named in the purpose.
	named := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2023-05-02"), Amount: dec("-900"),
		Currency: "EUR", Name: "Max Mustermann", Purpose: "Mietkaution Wohnung 3. OG", CounterpartyIBAN: "DE02120300000000202051"}
	small := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2025-01-12"), Amount: dec("-100"),
		Currency: "EUR", Name: "Kaution Fahrradbox", Purpose: "Kaution"}
	got := detectDeposits(append(append(rent, kaution, nachzahlung, small), named))
	if len(got) != 2 || got[0].Booking.ID != named.ID || got[1].Booking.ID != kaution.ID || got[1].IBAN != landlordIBAN {
		t.Fatalf("deposits %+v", got)
	}
}

func TestMoveOut(t *testing.T) {
	owner := uuid.New()
	today := day("2026-06-01")
	groups := rentGroups(rentBookings(owner, day("2025-02-01"), 14, "1000")) // last rent 2026-03-01
	r := Receivable{Kind: port.KindDeposit, Counterparty: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN}
	// Without a contract end the rent stopping gives an estimated move-out at that month's end.
	mo, est, cid := moveOut(r, nil, groups, today)
	if mo == nil || mo.Format(time.DateOnly) != "2026-03-31" || !est || cid != nil {
		t.Fatalf("rent stop: %v %v %v", mo, est, cid)
	}
	// The contract whose name the landlord's shares wins with its end.
	other := RentContract{ID: uuid.New(), Name: "Garage Müller", Merchant: "Müller"}
	flat := RentContract{ID: uuid.New(), Name: "Wohnung", Merchant: "Schmidt Hausverwaltung", Ends: dayp("2026-04-30")}
	mo, est, cid = moveOut(r, []RentContract{other, flat}, groups, today)
	if mo == nil || mo.Format(time.DateOnly) != "2026-04-30" || est || cid == nil || *cid != flat.ID {
		t.Fatalf("contract: %v %v %v", mo, est, cid)
	}
	// Still paying rent and the contract runs: nothing known.
	groups = rentGroups(rentBookings(owner, day("2025-02-01"), 16, "1000"))
	if mo, _, _ := moveOut(r, []RentContract{{ID: uuid.New(), Merchant: "Schmidt"}}, groups, today); mo != nil {
		t.Fatalf("running tenancy %v", mo)
	}
}

func credit(name, iban, purpose, date, amount string) finport.Booking {
	return finport.Booking{ID: uuid.New(), BookingDate: day(date), Amount: dec(amount), Currency: "EUR", Name: name,
		CounterpartyIBAN: iban, Purpose: purpose}
}

// TestMatchLoan is the acceptance case: a loan of 300 € closes when 300 € come back from the
// friend's IBAN; parts add up; a stranger's 300 € do not count.
func TestMatchLoan(t *testing.T) {
	anna := "DE44500105175407324931"
	loan := Receivable{ID: uuid.New(), Kind: port.KindLoanToPerson, Status: StatusOpen, Counterparty: "Anna Schäfer",
		CounterpartyIBAN: anna, Amount: decp("300"), Currency: "EUR", OriginOn: dayp("2026-10-01"), CreatedAt: day("2026-10-01")}
	stranger := credit("Bob Meier", "DE02100100100006820101", "", "2026-10-05", "300")
	early := credit("Anna Schaefer", anna, "", "2026-09-20", "300") // before the loan
	back := credit("ANNA SCHAEFER", anna, "Danke!", "2026-10-20", "300")
	v := matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{stranger, early, back}})[loan.ID]
	if !v.Paid || len(v.Credits) != 1 || v.Credits[0] != back.ID || !v.Received.Equal(dec("300")) ||
		v.PaidOn.Format(time.DateOnly) != "2026-10-20" {
		t.Fatalf("verdict %+v", v)
	}
	// Two instalments.
	p1 := credit("Anna Schäfer", anna, "Rate 1", "2026-10-15", "100")
	p2 := credit("Anna Schäfer", anna, "Rate 2", "2026-11-15", "200")
	v = matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{p1}})[loan.ID]
	if v.Paid || !v.Received.Equal(dec("100")) {
		t.Fatalf("partial %+v", v)
	}
	v = matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{p1, p2}})[loan.ID]
	if !v.Paid || len(v.Credits) != 2 {
		t.Fatalf("instalments %+v", v)
	}
	// Taken credits are not used again; by name alone the exact amount still matches.
	v = matchAll(matchInput{Receivables: []Receivable{loan}, Credits: []finport.Booking{back},
		Taken: map[uuid.UUID]bool{back.ID: true}})[loan.ID]
	if v.Paid {
		t.Fatal("taken credit used")
	}
	byName := loan
	byName.CounterpartyIBAN = ""
	v = matchAll(matchInput{Receivables: []Receivable{byName}, Credits: []finport.Booking{credit("Anna Schaefer", "", "", "2026-10-20", "300")}})[loan.ID]
	if !v.Paid {
		t.Fatal("by name")
	}
	// By name a partial payment is not enough evidence (another Anna may pay something).
	v = matchAll(matchInput{Receivables: []Receivable{byName}, Credits: []finport.Booking{credit("Anna Schaefer", "", "", "2026-10-20", "50")}})[loan.ID]
	if v.Paid || len(v.Credits) != 0 {
		t.Fatal("partial by name")
	}
}

func TestMatchOthers(t *testing.T) {
	created := day("2026-09-01")
	rail := Receivable{ID: uuid.New(), Kind: port.KindRailComp, Status: StatusClaimed, Title: "ICE 1234",
		Counterparty: "DB Fernverkehr", Currency: "EUR", CreatedAt: created, OriginOn: dayp("2026-08-30")}
	flight := Receivable{ID: uuid.New(), Kind: port.KindFlightComp, Status: StatusClaimed, Counterparty: "Lufthansa",
		Reference: "AB12-CD34", Amount: decp("400"), Currency: "EUR", CreatedAt: created, OriginOn: dayp("2026-08-01")}
	deposit := Receivable{ID: uuid.New(), Kind: port.KindDeposit, Status: StatusOpen, Counterparty: "Hausverwaltung Schmidt",
		CounterpartyIBAN: landlordIBAN, Amount: decp("2500"), Currency: "EUR", CreatedAt: created, OriginOn: dayp("2023-01-10")}
	dbPay := credit("DB Fernverkehr AG", "", "Fahrgastrechte Erstattung 4711", "2026-09-20", "23.45")
	lhPay := credit("Deutsche Lufthansa AG", "", "Ihre Referenz AB12CD34 Ausgleichszahlung", "2026-10-02", "400")
	// The Kaution comes back in two parts, with interest.
	k1 := credit("Hausverwaltung Schmidt", landlordIBAN, "Rueckzahlung Kaution", "2026-10-01", "2000")
	k2 := credit("Hausverwaltung Schmidt", landlordIBAN, "Rest Kaution + Zinsen", "2027-01-15", "520")
	got := matchAll(matchInput{Receivables: []Receivable{rail, flight, deposit}, Credits: []finport.Booking{dbPay, lhPay, k1, k2}})
	if v := got[rail.ID]; !v.Paid || v.Credits[0] != dbPay.ID {
		t.Errorf("rail %+v", v)
	}
	if v := got[flight.ID]; !v.Paid || v.Credits[0] != lhPay.ID {
		t.Errorf("flight %+v", v)
	}
	if v := got[deposit.ID]; !v.Paid || len(v.Credits) != 2 || !v.Received.Equal(dec("2520")) {
		t.Errorf("deposit %+v", v)
	}
	// Two loans to people with the same name and amount: the credit is ambiguous and settles neither.
	a := Receivable{ID: uuid.New(), Kind: port.KindLoanToPerson, Status: StatusOpen, Counterparty: "Jonas", Amount: decp("50"),
		Currency: "EUR", CreatedAt: created}
	b := a
	b.ID = uuid.New()
	got = matchAll(matchInput{Receivables: []Receivable{a, b}, Credits: []finport.Booking{credit("Jonas Weber", "", "", "2026-09-10", "50")}})
	if got[a.ID].Paid || got[b.ID].Paid {
		t.Error("tie settled")
	}
	// The story of the outgoing booking is evidence enough.
	c := credit("PayPal Europe", "", "", "2026-09-12", "50")
	got = matchAll(matchInput{Receivables: []Receivable{a}, Credits: []finport.Booking{c}, Story: map[uuid.UUID][]uuid.UUID{a.ID: {c.ID}}})
	if !got[a.ID].Paid {
		t.Error("story credit")
	}
}

func TestCandidates(t *testing.T) {
	r := Receivable{ID: uuid.New(), Kind: port.KindInsurancePayout, Status: StatusOpen, Counterparty: "Allianz",
		Amount: decp("500"), Currency: "EUR", CreatedAt: day("2026-09-01")}
	near := credit("Allianz Versicherungs-AG", "", "Schaden 123", "2026-10-01", "450") // Selbstbeteiligung
	exact := credit("Someone", "", "", "2026-10-02", "500")
	noise := credit("Someone else", "", "", "2026-10-03", "12")
	cs := candidates(r, []finport.Booking{noise, exact, near}, nil, nil)
	if len(cs) != 2 || cs[0].Booking.ID != near.ID || cs[0].Fits || cs[1].Booking.ID != exact.ID || !cs[1].Fits {
		t.Fatalf("candidates %+v", cs)
	}
}

func TestFoldAndWords(t *testing.T) {
	if !sharesWord("Anna Schäfer", "ANNA SCHAEFER") || sharesWord("Deutsche Bank", "Deutsche Post") ||
		!sharesWord("Müller", "Mueller Immobilien GmbH") || sharesWord("", "x") {
		t.Error("sharesWord")
	}
	if eur(dec("1234.5"), "ru") != "1 234,50 €" || eur(dec("300"), "en") != "€300" {
		t.Errorf("eur %s %s", eur(dec("1234.5"), "ru"), eur(dec("300"), "en"))
	}
}

// TestDepositWithFirstRent: one transfer paid the Kaution and the first month's rent (no separate
// rent that month): the proposal is the Kaution alone (audit 2026-11: 3.36 rents → 2.36).
func TestDepositWithFirstRent(t *testing.T) {
	owner := uuid.New()
	rent := rentBookings(owner, day("2025-03-01"), 10, "1000")
	both := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2025-01-28"), Amount: dec("-3360"),
		Currency: "EUR", Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN}
	got := detectDeposits(append(rent, both))
	if len(got) != 1 || got[0].Booking.ID != both.ID || !got[0].Amount.Equal(dec("2360")) {
		t.Fatalf("deposits %+v", got)
	}
	// A Kaution of 2.6 rents is all Kaution, whether the first rent comes a month later or not.
	plain := both
	plain.Amount = dec("-2600")
	if got := detectDeposits(append(slices.Clone(rent), plain)); len(got) != 1 || !got[0].Amount.Equal(dec("2600")) {
		t.Errorf("plain Kaution %+v", got)
	}
	// Paid three months before the move-in: no first rent inside.
	early := both
	early.BookingDate = day("2024-12-01")
	if got := detectDeposits(append(slices.Clone(rent), early)); len(got) != 1 || !got[0].Amount.Equal(dec("3360")) {
		t.Errorf("early Kaution %+v", got)
	}
	// A prorated first rent paid separately: the transfer is the Kaution alone.
	prorated := finport.Booking{ID: uuid.New(), OwnerID: owner, BookingDate: day("2025-02-10"), Amount: dec("-600"),
		Currency: "EUR", Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN}
	if got := detectDeposits(append(slices.Clone(rent), both, prorated)); len(got) != 1 || !got[0].Amount.Equal(dec("3360")) {
		t.Errorf("with prorated rent %+v", got)
	}
	// The combined transfer booked as rent itself (it is the landlord's first payment).
	asRent := both
	asRent.CategoryKey = rentCategory
	if got := detectDeposits(append(slices.Clone(rent), asRent)); len(got) != 1 || !got[0].Amount.Equal(dec("2360")) {
		t.Errorf("booked as rent %+v", got)
	}
	// Later rent rises do not change the rent taken off.
	risen := append(slices.Clone(rent), rentBookings(owner, day("2026-01-01"), 10, "1200")...)
	if got := detectDeposits(append(risen, both)); len(got) != 1 || !got[0].Amount.Equal(dec("2360")) {
		t.Errorf("after rises %+v", got)
	}
}

// TestDepositWithoutRentLaw: without a rent law a Kaution has no expected day and no claim
// deadline; the other kinds keep theirs (ADR 0004 §5).
func TestDepositWithoutRentLaw(t *testing.T) {
	none := legal{DeadlineRules: deBE.Rules}
	if _, ok := depositExpected(none, day("2026-03-31")); ok {
		t.Error("an expected day without a rent law")
	}
	if claimDeadline(none, port.KindDeposit, nil, ptrDay("2026-03-31"), nil) != nil {
		t.Error("a Kaution's claim deadline without a rent law")
	}
	if claimDeadline(none, port.KindOther, nil, nil, ptrDay("2026-03-31")) == nil {
		t.Error("the other kinds keep their limitation")
	}
}

func ptrDay(s string) *time.Time { d := day(s); return &d }
