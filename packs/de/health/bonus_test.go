package health

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

func TestClassify(t *testing.T) {
	for title, want := range map[string]Kind{
		"Zahnarzt Dr. Müller":           KindDentist,
		"Professionelle Zahnreinigung":  KindDentist,
		"Стоматолог":                    KindDentist,
		"Grippeimpfung":                 KindVaccination,
		"FSME Auffrischung":             KindVaccination,
		"Прививка от клеща":             KindVaccination,
		"Gesundheits-Check-up Hausarzt": KindCheckup,
		"Hautkrebs-Screening":           KindScreening,
		"Krebsvorsorge Gynäkologie":     KindScreening,
	} {
		if got, ok := classify(title); !ok || got != want {
			t.Errorf("%q: %q %v", title, got, ok)
		}
	}
	for _, title := range []string{"Team lunch", "Zahlung Miete", "Dentsply call", ""} {
		if k, ok := classify(title); ok {
			t.Errorf("%q classified as %s", title, k)
		}
	}
}

func TestDeadline(t *testing.T) {
	p := DefaultProfile()
	if got := p.deadline(2026); !got.Equal(time.Date(2027, 3, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("default %s", got)
	}
	p.BonusDeadlineMonth, p.BonusDeadlineDay = 2, 31
	if got := p.deadline(2027); !got.Equal(time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("clamped %s", got)
	}
}

func booking(day string, amount, name, iban, purpose string) finport.Booking {
	return finport.Booking{ID: uuid.New(), BookingDate: civil(mustDay(day)), Amount: decimal.RequireFromString(amount), Currency: "EUR",
		Name: name, CounterpartyIBAN: iban, Purpose: purpose}
}

func mustDay(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestMatchPayout(t *testing.T) {
	me := uuid.New()
	in := insured{userID: me}
	own := func(b finport.Booking) finport.Booking { b.OwnerID = me; return b }
	p := Profile{InsurerName: "Nordlicht Krankenkasse", BonusProgramme: true}
	bonus := own(booking("2026-04-14", "150.00", "NORDLICHT KRANKENKASSE", "DE00NLK", "NLK-Bonusprogramm 2025 Auszahlung"))
	refund := own(booking("2026-05-02", "42.10", "Nordlicht Krankenkasse", "DE00NLK", "Erstattung Rechnung 4711"))
	other := own(booking("2026-04-14", "150.00", "AOK Nordost", "DE00AOK", "Bonus 2025"))
	salary := own(booking("2026-04-30", "4100.00", "Nordlicht Krankenkasse", "DE00NLK", "Gehalt"))
	lastYear := own(booking("2025-04-14", "150.00", "Nordlicht Krankenkasse", "DE00NLK", "Bonus 2024"))
	all := []finport.Booking{bonus, refund, other, salary, lastYear}
	got := matchPayout(all, p, in, 2025)
	if len(got) != 1 || got[0].ID != bonus.ID {
		t.Fatalf("worded: %+v", got)
	}
	// A credit that names no bonus is never the payout, handed in or not.
	plain := own(booking("2026-04-14", "100.00", "NLK", "", "Gutschrift"))
	if got := matchPayout([]finport.Booking{plain}, Profile{InsurerName: "NLK"}, in, 2025); len(got) != 0 {
		t.Errorf("plain: %+v", got)
	}
	// By IBAN, whatever the name.
	byIBAN := own(booking("2026-03-01", "80.00", "Gesundheitsbonus", "DE12 3456 7890 1234 5678 90", "Bonus"))
	if got := matchPayout([]finport.Booking{byIBAN}, Profile{InsurerIBAN: "DE12345678901234567890"}, in, 2025); len(got) != 1 {
		t.Errorf("iban: %+v", got)
	}
	// Generic words never identify the insurer.
	if got := matchPayout([]finport.Booking{other}, Profile{InsurerName: "Die Krankenkasse"}, in, 2025); len(got) != 0 {
		t.Errorf("generic: %+v", got)
	}
}

// Regression (review finding 3): ordinary insurer refunds are not the bonus payout, whether one or
// two arrive, so the match cannot flip as more refunds come in.
func TestMatchPayoutIgnoresRefunds(t *testing.T) {
	me := uuid.New()
	in := insured{userID: me}
	p := Profile{InsurerName: "Nordlicht Krankenkasse"}
	pzr := booking("2026-03-02", "40.00", "Nordlicht Krankenkasse", "", "Erstattung Professionelle Zahnreinigung")
	osteo := booking("2026-03-20", "60.00", "Nordlicht Krankenkasse", "", "Erstattung Osteopathie")
	bonus := booking("2026-05-10", "120.00", "Nordlicht Krankenkasse", "", "Bonusprogramm 2025")
	for _, b := range []*finport.Booking{&pzr, &osteo, &bonus} {
		b.OwnerID = me
	}
	if got := matchPayout([]finport.Booking{pzr}, p, in, 2025); len(got) != 0 {
		t.Errorf("one refund: %+v", got)
	}
	if got := matchPayout([]finport.Booking{pzr, osteo}, p, in, 2025); len(got) != 0 {
		t.Errorf("two refunds: %+v", got)
	}
	if got := matchPayout([]finport.Booking{pzr, osteo, bonus}, p, in, 2025); len(got) != 1 || got[0].ID != bonus.ID {
		t.Errorf("bonus among refunds: %+v", got)
	}
}

// Regression (review finding 4): on a joint account the account owner is not the insured; the
// booking counts only for the person its purpose names (member number or given name).
func TestMatchPayoutJointAccount(t *testing.T) {
	owner, spouse := uuid.New(), uuid.New()
	p := Profile{InsurerName: "Nordlicht Krankenkasse"}
	joint := func(purpose string) finport.Booking {
		b := booking("2026-04-14", "100.00", "Nordlicht Krankenkasse", "", purpose)
		b.OwnerID, b.Shared = owner, true
		return b
	}
	mine := joint("NLK-Bonus 2025 Versicherter A123456789 Max Muster")
	hers := joint("NLK-Bonus 2025 Versicherte B987654321 Anna Muster")
	anon := joint("NLK-Bonus 2025")
	all := []finport.Booking{mine, hers, anon}
	ownerIn := insured{userID: owner, memberNo: "A123456789"}
	if got := matchPayout(all, p, ownerIn, 2025); len(got) != 1 || got[0].ID != mine.ID {
		t.Errorf("owner by member number: %+v", got)
	}
	spouseIn := insured{userID: spouse, givenName: "anna"}
	if got := matchPayout(all, p, spouseIn, 2025); len(got) != 1 || got[0].ID != hers.ID {
		t.Errorf("spouse by given name: %+v", got)
	}
	// Without either, a joint-account credit is nobody's: the owner does not get the spouse's.
	if got := matchPayout(all, p, insured{userID: owner}, 2025); len(got) != 0 {
		t.Errorf("unidentified: %+v", got)
	}
	// The spouse's private account is never the caller's.
	priv := booking("2026-04-14", "100.00", "Nordlicht Krankenkasse", "", "Bonus 2025")
	priv.OwnerID = spouse
	if got := matchPayout([]finport.Booking{priv}, p, ownerIn, 2025); len(got) != 0 {
		t.Errorf("spouse private: %+v", got)
	}
}

func TestBonusheftAndCounts(t *testing.T) {
	es := []Entry{
		{Kind: KindDentist, DoneOn: mustDay("2026-03-03"), Status: StatusDismissed},
		{Kind: KindCheckup, DoneOn: mustDay("2026-03-03"), Status: StatusProposed},
		{Kind: KindDentist, DoneOn: mustDay("2025-05-03"), Status: StatusConfirmed},
	}
	if hasDentist(es, 2026) || !hasDentist(es, 2025) {
		t.Error("dentist")
	}
	if countYear(es, 2026) != 1 || countYear(es, 2025) != 1 {
		t.Error("counts")
	}
}
