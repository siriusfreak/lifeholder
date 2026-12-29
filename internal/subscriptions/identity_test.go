package subscriptions

import (
	"slices"
	"testing"
)

func TestBrandAliases(t *testing.T) {
	for in, want := range map[string]string{
		"ANTHROPIC* CLAUDE SUB":            "anthropic",
		"Anthropic, PBC":                   "anthropic",
		"CLAUDE.AI SUBSCRIPTION":           "anthropic",
		"CLAUDE":                           "anthropic",
		"O2 World Berlin":                  "", // the arena, not the telecom
		"Telefonica O2 Mobilfunk":          "o2",
		"Google":                           "google",
		"GOOGLE YOUTUBE SU · PayPal":       "google",
		"GOOGLE *YouTubePremium":           "google",
		"Google Payment Ireland Ltd":       "google",
		"YouTube Premium":                  "google",
		"Apple":                            "apple",
		"ITUNESAPPST APPLE · PayPal":       "apple",
		"APPLE.COM/BILL":                   "apple",
		"iTunes.com":                       "apple",
		"AWS EMEA":                         "aws",
		"Amazon Web Services EMEA SARL":    "aws",
		"Amazon Prime":                     "amazon",
		"AMZN Digital Germany":             "amazon",
		"Audible GmbH":                     "audible",
		"Spotify AB":                       "spotify",
		"PAYPAL *SPOTIFY":                  "spotify",
		"NETFLIX.COM 866-579":              "netflix",
		"Netflix International B.V.":       "netflix",
		"Microsoft Ireland Operations":     "microsoft",
		"MSFT *Microsoft 365":              "microsoft",
		"Adobe Systems Software Ireland":   "adobe",
		"Dropbox International":            "dropbox",
		"GitHub, Inc.":                     "github",
		"OpenAI, LLC":                      "openai",
		"CHATGPT SUBSCRIPTION":             "openai",
		"Telekom Deutschland GmbH":         "telekom",
		"Vodafone GmbH":                    "vodafone",
		"Telefonica Germany GmbH & Co OHG": "o2",
		"O2":                               "o2",
		"1&1 Telecom GmbH":                 "1und1",
		"1 & 1 Versatel":                   "1und1",
		"BVG":                              "bvg",
		"Berliner Verkehrsbetriebe":        "bvg",
		"Deutschlandticket":                "deutschlandticket",
		"DB Vertrieb GmbH":                 "db",
		"Deutsche Bahn":                    "db",
		"McFit GmbH 4711 Berlin":           "mcfit",
		"RSG Group GmbH":                   "mcfit",
		"Urban Sports GmbH":                "urbansports",
		"Hetzner Online GmbH":              "hetzner",
		"Disney+":                          "disney",
		"PAYPAL *DISNEYPLUS":               "disney",
		"DAZN Limited":                     "dazn",
		"Patreon* Membership":              "patreon",
		"PATREON":                          "patreon",
		"Patreon, Inc.":                    "patreon",
		"STEAMPOWERED.COM":                 "steam",
		"Valve Corporation":                "steam",
		"Steam Reinigung GmbH":             "",
		"GOOGLE *Google Play":              "google",
		"App Store":                        "apple",
		"Odysso Prime M":                   "",
		"PayPal Europe S.a.r.l. et Cie":    "",
		"Claude Müller":                    "", // a person, not Claude.ai
		"Deutsche Rentenversicherung":      "",
	} {
		if got := brandOf(in); got != want {
			t.Errorf("brandOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIdentityTokens(t *testing.T) {
	for in, want := range map[string][]string{
		"ANTHROPIC* CLAUDE SUB":         {"anthropic", "claude"},
		"Anthropic, PBC":                {"anthropic"},
		"AWS EMEA":                      {"aws"},
		"Amazon Web Services EMEA SARL": {"amazon"},
		"ITUNESAPPST APPLE · PayPal":    {"apple"},
		"GOOGLE YOUTUBE SU · PayPal":    {"google", "youtube"},
		"Google Payment Ireland Ltd":    {"google"},
		"Odysso Prime M":                {"odysso"}, // «Prime» is a plan, not a company
		"Spotify Premium Family":        {"spotify"},
		"Fitness First Germany GmbH":    {"first"},
		"Spotify AB":                    {"spotify"},
		"PayPal":                        nil,
		"VISA 4711 SUMUP *Cafe Bla":     {"cafe", "bla"},
	} {
		if got := identityTokens(in); !slices.Equal(got, want) {
			t.Errorf("identityTokens(%q) = %q, want %q", in, got, want)
		}
	}
	if identityKey("PayPal") != "" || identityKey("Odysso Prime M") != "odysso" || identityKey("Anthropic, PBC") != "brand:anthropic" {
		t.Errorf("identity keys %q %q %q", identityKey("PayPal"), identityKey("Odysso Prime M"), identityKey("Anthropic, PBC"))
	}
}

// The root cause of duplicates: legal forms, regions and descriptor noise counted as
// specific words, so the mail signal never matched the bank subscription.
func TestNameScoreIgnoresNoise(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		ok   bool
	}{
		{"ANTHROPIC* CLAUDE SUB", "Anthropic, PBC", true},
		{"AWS EMEA", "Amazon Web Services", true},
		{"ITUNESAPPST APPLE · PayPal", "Apple", true},
		{"GOOGLE YOUTUBE SU · PayPal", "Google Payment Ireland Ltd", true},
		{"Stadtwerke München GmbH", "Stadtwerke Muenchen", true},
		{"Odysso Prime M", "Apple", false},
		{"Deutsche Bahn", "Deutsche Telekom", false},
		{"PayPal", "Spotify AB", false},
	} {
		if got := sameName(tc.a, tc.b); got != tc.ok {
			t.Errorf("sameName(%q, %q) = %v", tc.a, tc.b, got)
		}
	}
}

// A PayPal/Klarna booking is named by the merchant behind it from the bank's own data: finance's
// merchant normalisation (party name or purpose), else a well-known brand in the purpose.
func TestSeriesKeyWrappedMerchant(t *testing.T) {
	for _, tc := range []struct {
		name       string
		in         BookingIn
		key, label string
	}{
		{"finance merchant", BookingIn{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", MerchantKey: "spotify ab", MerchantName: "Spotify AB",
			Purpose: "1043219876543 PP.6043.PP"}, "via:paypal:spotify", "Spotify AB · PayPal"},
		{"finance says paypal", BookingIn{Name: "PayPal Europe", MerchantKey: "paypal", MerchantName: "PayPal"}, "via:paypal", "PayPal"},
		{"brand in purpose", BookingIn{Name: "PayPal Europe", Purpose: "1043219876543 PP.6043.PP . SPOTIFY P2B4C9 Abo"},
			"via:paypal:spotify", "Spotify · PayPal"},
		{"klarna brand", BookingIn{Name: "Klarna Bank AB", Purpose: "Netflix Monatsabo 2026-11"}, "via:klarna:netflix", "Netflix · Klarna"},
		// What finance really gives for a PayPal booking without «Einkauf bei» (merchant.go): PayPal.
		{"finance paypal, merchant in purpose", BookingIn{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", MerchantKey: "paypal",
			MerchantName: "PayPal", Purpose: "1000000000003 PP.0000.PP . Spotify AB"}, "via:paypal:spotify", "Spotify · PayPal"},
		{"finance paypal, nothing in purpose", BookingIn{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", MerchantKey: "paypal",
			MerchantName: "PayPal", Purpose: "1000000000003 PP.0000.PP"}, "via:paypal", "PayPal"},
		{"the processor's own brand is no merchant", BookingIn{Name: "GOOGLE PAY", MerchantKey: "google", MerchantName: "Google"},
			"via:googlepay", "Google Pay"},
		{"two brands in a purpose name none", BookingIn{Name: "PayPal Europe", MerchantKey: "paypal", MerchantName: "PayPal",
			Purpose: "1043219876543 PP.6043.PP Google Pay Apple"}, "via:paypal", "PayPal"},
		{"short spellings in a purpose are no brand", BookingIn{Name: "PayPal Europe", MerchantKey: "paypal", MerchantName: "PayPal",
			Purpose: "1043219876543 PP.6043.PP o2 aws goog"}, "via:paypal", "PayPal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, label, _, ok := SeriesKey(tc.in)
			if !ok || key != tc.key || label != tc.label {
				t.Fatalf("got %q %q %v", key, label, ok)
			}
		})
	}
}
