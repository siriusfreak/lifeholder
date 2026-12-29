package dunning

import "testing"

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"Musterpraxis Dr. med. Beispiel Die Behandlung führten wir für Patient": "Musterpraxis Dr. med. Beispiel",
		"Zahnarztpraxis Beispiel führten wir für Patient":                       "Zahnarztpraxis Beispiel",
		"Beispiel Abrechnung GmbH. Die Behandlung von Patientin":                "Beispiel Abrechnung GmbH",
		"Müller und Partner mbH":                                                "Müller und Partner mbH",
		"Gesellschaft für Beispiele e.V.":                                       "Gesellschaft für Beispiele e.V",
		"Shop Beispiel vom 12.03.2026":                                          "Shop Beispiel",
		"Fernsprech Nordwest GmbH":                                              "Fernsprech Nordwest GmbH",
		"Praxis Beispiel und":                                                   "Praxis Beispiel",
		// Cut at the pattern's limit mid-word: the partial word goes with the sentence.
		"Beispielpraxis Am Markt Abrechnungsstelle Nord Ost West Sued Beispiel derzei": "Beispielpraxis Am Markt Abrechnungsstelle Nord Ost West Sued Beispiel",
		// Brands written in lowercase come through whole up to their legal form.
		"eins energie in sachsen GmbH":                    "eins energie in sachsen GmbH",
		"E wie einfach GmbH":                              "E wie einfach GmbH",
		"beispiel strom GmbH & Co. KG":                    "beispiel strom GmbH & Co. KG",
		"beispiel strom GmbH derzeit offen":               "beispiel strom GmbH",
		"beispiel strom AG. Die Forderung ist fällig":     "beispiel strom AG",
		"Praxis Beispiel derzeit noch offen Muster GmbH.": "Praxis Beispiel derzeit noch offen Muster GmbH",
	} {
		if got := cleanName(in); got != want {
			t.Errorf("cleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIssuerName(t *testing.T) {
	for in, want := range map[string]string{
		"donotreply@mail.example-shop.de":           "example-shop.de",
		"Example Shop <donotreply@example-shop.de>": "Example Shop",
		"<noreply@billing.example.com>":             "example.com",
		"Musterinkasso GmbH":                        "Musterinkasso GmbH",
		"":                                          "",
	} {
		if got := issuerName(in); got != want {
			t.Errorf("issuerName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDropPeople(t *testing.T) {
	people := []string{"Erika Mustermann", "Max"}
	for _, tc := range []struct {
		in   string
		full bool
		want string
	}{
		// The patients the practice bills are household members (or the letter's addressee).
		{"Praxis Dr. Beispiel und Erika Mustermann", false, "Praxis Dr. Beispiel"},
		{"Praxis Dr. Beispiel und Max Mustermann", false, "Praxis Dr. Beispiel"},
		// Unknown people stay unless the capture ran to the limit.
		{"Praxis Beispiel und Hans Muster", false, "Praxis Beispiel und Hans Muster"},
		{"Praxis Beispiel und Hans Muster", true, "Praxis Beispiel"},
		// The name's own parts stay: a title, a legal form, nothing after "und".
		{"Praxis Dr. Beispiel und Dr. Mustermann", true, "Praxis Dr. Beispiel und Dr. Mustermann"},
		{"Müller und Partner mbH", true, "Müller und Partner mbH"},
		{"Müller und Mustermann GmbH", false, "Müller und Mustermann GmbH"},
		{"Erika Mustermann", false, "Erika Mustermann"},
	} {
		if got := dropPeople(tc.in, people, tc.full); got != tc.want {
			t.Errorf("dropPeople(%q, full=%v) = %q, want %q", tc.in, tc.full, got, tc.want)
		}
	}
}

func TestParseCreditorWithoutAddressee(t *testing.T) {
	// The practice's header names the patients; one is the addressee, one a household member.
	text := "Frau\nErika Beispiel\nMusterweg 1\n\nZahlungserinnerung\n" +
		"Gläubiger: Zahnarztpraxis Muster und Erika Beispiel, Rechnung 2026-0042 vom 02.03.2026"
	if f := Parse(ReadInput{Subject: "Zahlungserinnerung", Text: text}); f.Creditor != "Zahnarztpraxis Muster" {
		t.Errorf("creditor = %q, want the practice alone", f.Creditor)
	}
	text = "Zahlungserinnerung\nGläubiger: Zahnarztpraxis Muster und Max Beispiel, Rechnung 2026-0042"
	if f := Parse(ReadInput{Subject: "Zahlungserinnerung", Text: text, People: []string{"Max"}}); f.Creditor != "Zahnarztpraxis Muster" {
		t.Errorf("creditor = %q, want the practice alone", f.Creditor)
	}
}
