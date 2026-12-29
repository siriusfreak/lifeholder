package shipments

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeNumber(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{" 00340 4341 6109 4000 501 ", "00340434161094000501", true},
		{"1z-999-aa1-01-2345-6784", "1Z999AA10123456784", true},
		{"tba123456789012", "TBA123456789012", true},
		{"12345", "12345", false},
		{"ABC!DEF123", "ABC!DEF123", false},
		{"", "", false},
	}
	for _, tc := range tests {
		got, ok := NormalizeNumber(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeNumber(%q) = %q %v, want %q %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestDetect(t *testing.T) {
	tests := []struct {
		name   string
		number string
		hint   CarrierID
		want   []CarrierID
	}{
		{"ups", "1Z999AA10123456784", "", []CarrierID{UPS}},
		{"amazon logistics", "TBA123456789012", "", []CarrierID{AmazonLogistics}},
		{"dhl sscc", "00340434161094000501", "", []CarrierID{DHL}},
		{"dhl jjd", "JJD000390000000000152", "", []CarrierID{DHL}},
		{"deutsche post einschreiben", "RR123456785DE", "", []CarrierID{DeutschePost}},
		{"hermes new format", "H1003210812345678901", "", []CarrierID{Hermes}},
		{"unique format ignores hint", "1Z999AA10123456784", DHL, []CarrierID{UPS}},
		{"14 digits: hermes or dpd", "01234567890123", "", []CarrierID{Hermes, DPD}},
		{"14 digits from a dpd mail", "01234567890123", DPD, []CarrierID{DPD, Hermes}},
		{"12 digits: dhl, gls or fedex", "340434188193", "", []CarrierID{DHL, GLS, FedEx}},
		{"12 digits from gls", "340434188193", GLS, []CarrierID{GLS, DHL, FedEx}},
		{"hint the format rules out", "01234567890123", UPS, []CarrierID{Hermes, DPD}},
		{"gls track id", "ZA1B2C3D", "", []CarrierID{GLS}},
		{"nothing", "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Detect(tc.number, tc.hint); !slices.Equal(got, tc.want) {
				t.Fatalf("Detect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSenderHint(t *testing.T) {
	tests := map[string]CarrierID{
		"noreply@dhl.de":                       DHL,
		"DHL Paket <paket@mail.dhl.de>":        DHL,
		"news@hermesworld.com":                 Hermes,
		"tracking@service.dpd.de":              DPD,
		"versandbestaetigung@amazon.de":        AmazonLogistics,
		"no-reply@ups.com":                     UPS,
		"info@zalando.de":                      "",
		"not an address":                       "",
		"evil@dhl.de.attacker.example":         "",
		"Deutsche Post <info@deutschepost.de>": DeutschePost,
		"GLS <noreply@gls-pakete.de>":          GLS,
		"Hermes Einrichtungs <x@myhermes.de> ": Hermes,
	}
	for from, want := range tests {
		if got := SenderHint(from); got != want {
			t.Errorf("SenderHint(%q) = %q, want %q", from, got, want)
		}
	}
}

func TestFindInText(t *testing.T) {
	tests := []struct {
		name, sender, text string
		want               []Candidate
	}{
		{"amazon mail with dhl number", "versand@amazon.de",
			"Ihre Bestellung 302-1234567-1234567 wurde versandt. Sendungsnummer: 00340434161094000501. Zustellung durch DHL.",
			[]Candidate{{"00340434161094000501", DHL}}},
		{"amazon logistics", "versand@amazon.de", "Track your package TBA123456789012 here.",
			[]Candidate{{"TBA123456789012", AmazonLogistics}}},
		{"grouped digits after a label", "noreply@dpd.de", "Ihre Paketnummer: 0123 4567 8901 23 – Zustellung morgen",
			[]Candidate{{"01234567890123", DPD}}},
		{"ups anywhere, lower case", "shop@example.test", "tracking 1z999aa10123456784 via UPS",
			[]Candidate{{"1Z999AA10123456784", UPS}}},
		{"russian label", "shop@example.test", "Трек-номер: RR123456785DE",
			[]Candidate{{"RR123456785DE", DeutschePost}}},
		{"order numbers are not parcels", "shop@example.test", "Bestellnummer 123456789012, Rechnung 98765432109876", nil},
		{"duplicates collapse", "noreply@dhl.de", "Sendungsnummer 00340434161094000501 / 00340434161094000501",
			[]Candidate{{"00340434161094000501", DHL}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := FindInText(tc.sender, tc.text); !slices.Equal(got, tc.want) {
				t.Fatalf("FindInText = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCarrierNamesAndURLs(t *testing.T) {
	for _, c := range AllCarriers {
		if !c.Valid() || c.DisplayName() == "" {
			t.Errorf("%s: invalid or unnamed", c)
		}
		u := c.TrackingURL("AB 12/34")
		if c == OtherCarrier {
			if u != "" {
				t.Errorf("other carrier has a URL %q", u)
			}
			continue
		}
		if !strings.HasPrefix(u, "https://") || strings.Contains(u, " ") || strings.Contains(u, "/34") {
			t.Errorf("%s: unsafe tracking URL %q", c, u)
		}
	}
	if CarrierID("royal_mail").Valid() {
		t.Error("unknown carrier valid")
	}
}

func TestStatusCodes(t *testing.T) {
	for _, s := range []StatusCode{StatusPending, StatusInTransit, StatusOutForDelivery, StatusReadyForPickup, StatusDelivered, StatusException, StatusReturned} {
		if !s.Valid() {
			t.Errorf("%s invalid", s)
		}
	}
	if !StatusDelivered.Terminal() || !StatusReturned.Terminal() || StatusException.Terminal() {
		t.Error("terminal statuses")
	}
	if !StatusReadyForPickup.Arrived() || StatusOutForDelivery.Arrived() {
		t.Error("arrived statuses")
	}
}

func TestNormalizeShop(t *testing.T) {
	for in, want := range map[string]string{"Amazon.de": "amazon", "www.otto.de": "otto", "eBay": "ebay",
		"Mein Laden": "mein_laden", "123shop": "", "": "", "Zalando SE": "zalando_se"} {
		if got := normalizeShop(in); got != want {
			t.Errorf("normalizeShop(%q) = %q, want %q", in, got, want)
		}
	}
	if ShopDisplayName("ebay") != "eBay" || ShopDisplayName("mein_laden") != "Mein Laden" {
		t.Error("display names")
	}
}
