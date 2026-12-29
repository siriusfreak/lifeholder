package klarna

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/finance/lumpdebits"
	"github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// TestPlugin builds the plugin alone (always active, no configuration): it contributes one
// splitter to finance's extension point, dials nothing and has no agent tools.
func TestPlugin(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	cs := host.Contributions[lumpdebits.LumpDebitSplitter](b.Graph)
	if len(cs) != 1 || cs[0].Unit != "klarna" || cs[0].Value.Name() != "Klarna" {
		t.Fatalf("contributions = %+v", cs)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

// TestSplitterAsFinanceUsedIt: the values finance's Klarna code had before the move (roadmap X7):
// the bookings it preselected, the mail window (5 + 20 days before the first debit, 10 after the
// last) and the booking an order stands for when its category is guessed.
func TestSplitterAsFinanceUsedIt(t *testing.T) {
	var s Splitter
	if s.CounterpartyLike() != "%klarna%" {
		t.Errorf("preselection %q", s.CounterpartyLike())
	}
	if b, a := s.MailWindow(); b != 25 || a != 10 {
		t.Errorf("mail window %d/%d", b, a)
	}
	if cp, p := s.OrderBooking("Beispielsoft"); cp != "Klarna Bank AB" || p != "Purchase at Beispielsoft" {
		t.Errorf("order booking %q/%q", cp, p)
	}
	neg := decimal.RequireFromString("-10")
	for _, tc := range []struct {
		cp, purpose string
		want        lumpdebits.LumpBooking
	}{
		{"Klarna Bank AB", "Purchase at Klarna", lumpdebits.LumpDebitBooking},
		{"Klarna Bank AB", "Purchase at Beispielsoft", lumpdebits.LumpShopBooking},
		{"Klarna Bank AB", "Klarna Bank 1234567890123", lumpdebits.LumpNone},
		{"REWE Markt", "Purchase at Klarna", lumpdebits.LumpNone},
	} {
		if got := s.Booking(tc.cp, tc.purpose, neg); got != tc.want {
			t.Errorf("%q/%q = %v, want %v", tc.cp, tc.purpose, got, tc.want)
		}
	}
}

// TestFinanceFixture replays the bookings and mails of finance's planning test (TestKlarnaSplitPlan,
// internal/finance/klarna_db_test.go) through the splitter: the debit of 451.15 is the three
// bank-paid orders of its day (the balance payment and the order a booking names left out), the
// debit of 100.00 has no exact sum and its two payments as candidates, as before the move.
func TestFinanceFixture(t *testing.T) {
	var s Splitter
	iban := "DE89370400440532013000"
	type booking struct{ date, amount, cp, purpose string }
	var debits []lumpdebits.LumpDebit
	var shops []lumpdebits.LumpShop
	for _, b := range []booking{{"2026-01-19", "-451.15", "Klarna Bank AB", "Purchase at Klarna"},
		{"2026-01-18", "-23.80", "Klarna Bank AB", "Purchase at Beispielsoft"},
		{"2025-12-16", "-100.00", "Klarna Bank AB", "Purchase at Klarna"}} {
		amt := decimal.RequireFromString(b.amount)
		switch s.Booking(b.cp, b.purpose, amt) {
		case lumpdebits.LumpDebitBooking:
			debits = append(debits, lumpdebits.LumpDebit{ID: uuid.New(), Date: day(b.date), Amount: amt, IBAN: iban})
		case lumpdebits.LumpShopBooking:
			shops = append(shops, lumpdebits.LumpShop{Date: day(b.date), Amount: amt.Neg()})
		}
	}
	mails := []mail.KlarnaMail{full("Musterreisen", "389.90", "2026-01-19", "P1"), full("Beispiel Software", "48.00", "2026-01-19", "P2"),
		full("Example Market", "13.25", "2026-01-19", "P3"),
		klarnaMail(mail.KlarnaFullPayment, "Muster Kurs", "64.00", "2026-01-19", "B1", "", true),
		full("Beispielsoft", "23.80", "2026-01-18", "BS"),
		full("Lidl", "33.00", "2025-12-16", "L1"), full("Rewe", "12.00", "2025-12-17", "R1")}
	res := s.Match(debits, s.Orders(mails), shops, map[uuid.UUID]bool{}, testMaxParts)
	if len(res) != 2 {
		t.Fatalf("%d results", len(res))
	}
	old, split := res[0], res[1]
	if old.Debit.Amount.String() != "-100" || old.Reason != lumpdebits.LumpNoExactSum || len(old.Candidates) != 2 {
		t.Fatalf("the debit of 100.00: %+v", old)
	}
	if split.Reason != "" || !slices.Equal(shopsOf(split.Parts), []string{"Beispiel Software", "Example Market", "Musterreisen"}) {
		t.Fatalf("the debit of 451.15: %+v", split)
	}
}
