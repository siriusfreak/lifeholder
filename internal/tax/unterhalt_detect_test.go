package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func uout(name, iban, purpose, amount string, day time.Time) Outflow {
	return Outflow{ID: uuid.New(), OwnerID: ownerID, AccountKind: AccountBank, BookingDate: day, Amount: dec(amount),
		Currency: "EUR", Name: name, Purpose: purpose, CounterpartyIBAN: iban}
}

func TestIsPersonName(t *testing.T) {
	for name, want := range map[string]bool{
		"Ivan Petrov": true, "PETROVA MARIA I.": true, "Иван Петров": true, "Olena Kovalenko-Shevchenko": true,
		"OOO Romashka": false, "ООО Ромашка": false, "Wise Europe SA": false, "Sberbank": false, "Ivan": false,
		"Booking.com BV": false, "Amazon EU S.a.r.l.": false, "Petrov 2000": false, "Deutsche Bank AG": false,
	} {
		if got := isPersonName(name); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}

func TestDetectUnterhalt(t *testing.T) {
	ru := "RU02 0445 2560 0407 0281 0412 3456 7890 1"
	outs := []Outflow{
		uout("Ivan Petrov", ru, "Unterhalt Mama", "-300", ud(2025, 1, 5)),
		uout("Ivan Petrov", ru, "", "-300", ud(2025, 2, 5)),
		uout("OOO Romashka", "KZ86 125K ZT50 0410 0100", "Invoice 12", "-900", ud(2025, 2, 6)),             // a company
		uout("Anna Schmidt", "DE89 3704 0044 0532 0130 00", "Miete", "-900", ud(2025, 2, 7)),               // German IBAN
		uout("Petr Sidorov", "UA22 3052 9900 0002 6001 2345 6789 0", "", "-200", ud(2025, 3, 1)),           // single, small
		uout("Oksana Sidorenko", "UA42 3052 9900 0002 6005 5500 0111 2", "", "-800", ud(2025, 3, 1)),       // single, large
		uout("Vera Example", "PL61 1090 1014 0000 0712 1981 2874", "own account", "-1000", ud(2025, 3, 2)), // the owner
		uout("Wise Europe SA", "BE68 5390 0754 7034", "To Maria Ivanova", "-250", ud(2025, 4, 1)),
		uout("Wise", "", "Wise transfer to Maria Ivanova ref 123", "-250", ud(2025, 5, 1)),
		uout("TransferWise", "", "top-up", "-100", ud(2025, 6, 1)),
		uout("TransferWise", "", "top-up", "-100", ud(2025, 7, 1)),
		uout("Ivan Petrov", ru, "refund", "50", ud(2025, 3, 5)), // incoming
	}
	internal := uout("Ivan Petrov", ru, "", "-300", ud(2025, 6, 5))
	internal.CategoryKey = "transfers.internal"
	outs = append(outs, internal)
	hits := detectUnterhalt(outs, []string{"Vera Example", "Oleg"}, dec("500"), nil)
	keys := map[string]int{}
	for _, h := range hits {
		keys[h.Key]++
	}
	ibanKey := "iban:" + unterhaltIBANHash(normalizeIBAN(ru))
	if keys[ibanKey] != 2 {
		t.Errorf("Ivan Petrov: %d hits, want 2 (%v)", keys[ibanKey], keys)
	}
	if keys["remit:wise:maria-ivanova"] != 2 || keys["remit:wise"] != 0 {
		t.Errorf("Wise hits %v", keys)
	}
	single := "iban:" + unterhaltIBANHash(normalizeIBAN("UA42 3052 9900 0002 6005 5500 0111 2"))
	if keys[single] != 1 {
		t.Errorf("a single transfer of 800 € counts: %v", keys)
	}
	if len(keys) != 3 {
		t.Errorf("unexpected recipients %v", keys)
	}
	for _, h := range hits {
		if h.Key == ibanKey && (h.Country != "RU" || h.Tail != "8901" || h.Channel != ChannelBank) {
			t.Errorf("hit %+v", h)
		}
		if h.Service == "wise" && h.Channel != ChannelRemittance {
			t.Errorf("wise channel %s", h.Channel)
		}
	}
}

func TestDetectDonations(t *testing.T) {
	iban := "DE12 3702 0500 0000 1234 56"
	outs := []Outflow{
		uout("UNICEF Deutschland", "DE57 3702 0500 0000 3000 00", "", "-50", ud(2025, 1, 1)),
		uout("Tierheim Berlin e.V.", iban, "Spende Mai", "-30", ud(2025, 5, 1)),
		uout("Tierheim Berlin e.V.", iban, "Dauerauftrag", "-30", ud(2025, 6, 1)), // same IBAN
		uout("Ärzte ohne Grenzen", "", "", "-400", ud(2025, 7, 1)),
		uout("REWE", "", "Einkauf", "-30", ud(2025, 7, 2)),
		uout("UNICEF", "", "", "20", ud(2025, 7, 3)), // incoming
	}
	hits := detectDonations(outs)
	reasons := map[string]int{}
	for _, h := range hits {
		reasons[h.Reason]++
	}
	if len(hits) != 4 || reasons["name"] != 2 || reasons["purpose"] != 1 || reasons["iban"] != 1 {
		t.Fatalf("hits %d reasons %v", len(hits), reasons)
	}
}

// Review regressions of the detection.
func TestDetectUnterhaltConfirmedBelowThreshold(t *testing.T) {
	ru := "RU02 0445 2560 0407 0281 0412 3456 7890 1"
	outs := []Outflow{uout("Ivan Petrov", ru, "", "-400", ud(2026, 3, 1))}
	key := "iban:" + unterhaltIBANHash(normalizeIBAN(ru))
	if hits := detectUnterhalt(outs, nil, dec("500"), nil); len(hits) != 0 {
		t.Fatalf("an unknown single 400 € transfer is no candidate: %v", hits)
	}
	if hits := detectUnterhalt(outs, nil, dec("500"), map[string]bool{key: true}); len(hits) != 1 {
		t.Fatalf("a confirmed recipient's transfer always counts: %v", hits)
	}
}

func TestDetectUnterhaltRemittanceOwnUse(t *testing.T) {
	outs := []Outflow{
		uout("Wise", "", "Top up balance", "-600", ud(2025, 1, 1)),
		uout("Wise", "", "Aufladung Guthaben", "-600", ud(2025, 2, 1)),
		uout("Wise", "", "Transfer to Vera Example own EUR account", "-600", ud(2025, 3, 1)),
		uout("Wise", "", "", "-600", ud(2025, 4, 1)), // unnamed transfers stay one candidate to sort out
	}
	hits := detectUnterhalt(outs, []string{"Vera Example"}, dec("500"), nil)
	if len(hits) != 1 || hits[0].Key != "remit:wise" {
		t.Fatalf("hits %+v", hits)
	}
}

func TestDetectDonationsServices(t *testing.T) {
	iban := "DE12 3702 0500 0000 9999 99"
	energy := uout("Greenpeace Energy eG", "DE11 3702 0500 0000 1111 11", "Abschlag Strom", "-80", ud(2025, 1, 1))
	kita := uout("DRK Kita Sonnenschein", "DE22 3702 0500 0000 2222 22", "Essensgeld", "-60", ud(2025, 1, 2))
	kita.CategoryKey = "children.childcare"
	outs := []Outflow{
		uout("Caritas Sozialstation Pflegedienst", "DE33 3702 0500 0000 3333 33", "Rechnung Pflege", "-400", ud(2025, 1, 3)),
		uout("Johanniter-Unfall-Hilfe e.V.", "DE44 3702 0500 0000 4444 44", "Hausnotruf Monatsbeitrag", "-30", ud(2025, 1, 4)),
		energy, kita,
		uout("Diakonie Hilfswerk", iban, "Spende Erdbeben", "-100", ud(2025, 2, 1)),         // Spende in the purpose
		uout("Diakonie Hilfswerk", iban, "Rechnung 2025-17 Pflege", "-250", ud(2025, 3, 1)), // same IBAN, a bill
		uout("UNICEF Shop", "", "Bestellung 123", "-25", ud(2025, 4, 1)),
	}
	hits := detectDonations(outs)
	if len(hits) != 1 || hits[0].Reason != "purpose" || !hits[0].Amount.Equal(dec("-100")) {
		t.Fatalf("only the explicit donation is a hit: %+v", hits)
	}
}
