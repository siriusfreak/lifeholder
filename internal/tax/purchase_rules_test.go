package tax

import (
	"testing"
)

func TestNormMerchant(t *testing.T) {
	cases := map[string]string{
		"Amazon.de":            "amazon.de",
		"Amazon EU S.à r.l.":   "amazon-eu-s.a-r.l",
		"REWE Markt GmbH":      "rewe-markt-gmbh",
		"Müller Drogerie":      "mueller-drogerie",
		"  ":                   unknownMerchantNorm,
		"TK Maxx":              "tk-maxx",
		"dm-drogerie markt":    "dm-drogerie-markt",
		"Deutsche Bahn":        "deutsche-bahn",
		"Hetzner Online GmbH":  "hetzner-online-gmbh",
		"Linden-Apotheke":      "linden-apotheke",
		"Admiral Direkt":       "admiral-direkt",
		"...Thalia!!!":         "thalia",
		"O'Reilly Media, Inc.": "o-reilly-media-inc",
	}
	for in, want := range cases {
		if got := normMerchant(in); got != want {
			t.Errorf("normMerchant(%q) = %q, want %q", in, got, want)
		}
	}
	if brandKey("amazon.de") != "amazon" || brandKey("amazon-eu-s.a-r.l") != "amazon" || brandKey("rewe") != "rewe" {
		t.Error("brandKey")
	}
}

// TestClassifyDeterministic: (merchant, desc) → (category, subcategory, final or to the LLM).
func TestClassifyDeterministic(t *testing.T) {
	ignore := &PurchasePref{MerchantNorm: "amazon.de", Action: "ignore"}
	classify := &PurchasePref{MerchantNorm: "hetzner", Action: "classify", Category: LineWKOther, Subcategory: "other",
		WorkShare: ptr(dec("1"))}
	cases := []struct {
		name     string
		in       ruleInput
		cat      LineCategory
		sub      string
		final    bool
		hint     string
		classify string
		note     string
	}{
		{name: "REWE milk", in: ruleInput{MerchantNorm: "rewe-markt-gmbh", Desc: "Milch 3,5%"}, cat: LineNone, sub: "none", final: true},
		{name: "Edeka", in: ruleInput{MerchantNorm: "edeka", Desc: "Einkauf"}, cat: LineNone, final: true, sub: "none"},
		{name: "dm token", in: ruleInput{MerchantNorm: "dm-drogerie-markt", Desc: "Zahnpasta"}, cat: LineNone, sub: "none", final: true},
		{name: "admiral is not dm", in: ruleInput{MerchantNorm: "admiral-direkt", Desc: "Versicherung"}, cat: LineUnclassified},
		{name: "transfer is not ns", in: ruleInput{MerchantNorm: "transfer-xyz", Desc: "Gebühr"}, cat: LineUnclassified},
		{name: "dbrand is not db", in: ruleInput{MerchantNorm: "dbrand", Desc: "Skin"}, cat: LineUnclassified},
		{name: "Amazon monitor hint", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Dell U2723QE Monitor"}, cat: LineUnclassified, hint: "peripheral"},
		{name: "Amazon keyboard hint", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Logitech MX Keys Tastatur"}, cat: LineUnclassified, hint: "peripheral"},
		{name: "iPhone case only a hint", in: ruleInput{MerchantNorm: "amazon.de", Desc: "iPhone 15 Hülle"}, cat: LineUnclassified, hint: "phone"},
		{name: "cable no final", in: ruleInput{MerchantNorm: "amazon.de", Desc: "USB-C Anschlusskabel 2m"}, cat: LineUnclassified},
		{name: "laptop hint", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Lenovo ThinkPad X1"}, cat: LineUnclassified, hint: "computer"},
		{name: "MacBook hint", in: ruleInput{MerchantNorm: "apple", Desc: "MacBook Air 13 M4"}, cat: LineUnclassified, hint: "computer"},
		{name: "gift card final", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Geschenkkarte 50 €"}, cat: LineNone, sub: "voucher", final: true},
		{name: "voucher anywhere", in: ruleInput{MerchantNorm: "thalia", Desc: "Gutschein"}, cat: LineNone, sub: "voucher", final: true},
		{name: "Amazon coffee", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Bio Kaffee 1kg"}, cat: LineNone, sub: "none", final: true},
		{name: "Telekom bill", in: ruleInput{MerchantNorm: "telekom-deutschland-gmbh", Desc: "Telekom Rechnung"},
			cat: LineWKOther, sub: subTelecom, final: true, classify: ruleTelecom, note: "telecom_flat"},
		{name: "Vodafone", in: ruleInput{MerchantNorm: "vodafone", Desc: "Kabel Internet"}, cat: LineWKOther, final: true, sub: subTelecom,
			classify: ruleTelecom},
		{name: "o2 token", in: ruleInput{MerchantNorm: "o2", Desc: "Mobilfunk"}, cat: LineWKOther, final: true, sub: subTelecom, classify: ruleTelecom},
		{name: "1&1", in: ruleInput{MerchantNorm: normMerchant("1&1 Telecom GmbH"), Desc: "DSL"}, cat: LineWKOther, final: true,
			sub: subTelecom, classify: ruleTelecom},
		{name: "device instalment on a phone bill to the LLM", in: ruleInput{MerchantNorm: "telekom-deutschland-gmbh",
			Desc: "Endgerät iPhone 16 Rate 12/24"}, cat: LineUnclassified, hint: "phone"},
		{name: "unknown provider by finance category", in: ruleInput{MerchantNorm: "stadtwerke-netz", Desc: "Glasfaser 500",
			FinCategories: []string{"housing.internet"}}, cat: LineWKOther, sub: subTelecom, final: true, classify: ruleTelecom},
		{name: "telecom booking tagged werbungskosten", in: ruleInput{MerchantNorm: "stadtwerke-netz", Desc: "Glasfaser",
			FinCategories: []string{"housing.internet"}, TaxTags: []string{"werbungskosten"}}, cat: LineWKOther, sub: subTelecom,
			final: true, classify: ruleTelecom},
		{name: "a subscription marked for Werbungskosten counts the bill", in: ruleInput{MerchantNorm: "vodafone",
			Desc: "Kabel Internet", InSubscription: true}, cat: LineNone, sub: "none", final: true, classify: ruleSubscription},
		{name: "Hetzner cloud", in: ruleInput{MerchantNorm: "hetzner-online-gmbh", Desc: "Hetzner Cloud"}, cat: LineArbeitsmittel, sub: "software_cloud", final: true},
		{name: "AWS before Amazon", in: ruleInput{MerchantNorm: "amazon-web-services", Desc: "AWS bill"}, cat: LineArbeitsmittel, sub: "software_cloud", final: true},
		{name: "GitHub", in: ruleInput{MerchantNorm: "github", Desc: "Copilot"}, cat: LineArbeitsmittel, sub: "software_cloud", final: true},
		{name: "Thalia book", in: ruleInput{MerchantNorm: "thalia", Desc: "Clean Code"}, cat: LineArbeitsmittel, sub: "literature", final: true},
		{name: "Udemy", in: ruleInput{MerchantNorm: "udemy", Desc: "Go course"}, cat: LineFortbildung, sub: "course", final: true},
		{name: "pharmacy", in: ruleInput{MerchantNorm: "linden-apotheke", Desc: "Ibuprofen"}, cat: LineKrankheit, sub: "medical", final: true},
		{name: "tax software", in: ruleInput{MerchantNorm: "wiso", Desc: "WISO Steuer 2025"}, cat: LineWKOther, sub: subSteuerberatung, final: true},
		{name: "Taxfix", in: ruleInput{MerchantNorm: normMerchant("Taxfix SE"), Desc: "Steuererklärung 2025"}, cat: LineWKOther,
			sub: subSteuerberatung, final: true},
		{name: "Lohnsteuerhilfeverein", in: ruleInput{MerchantNorm: normMerchant("Lohnsteuerhilfeverein Muster e.V."), Desc: "Beitrag 2026"},
			cat: LineWKOther, sub: subSteuerberatung, final: true},
		{name: "Steuerberater", in: ruleInput{MerchantNorm: normMerchant("Steuerberater Beispiel"), Desc: "Honorar ESt 2025"},
			cat: LineWKOther, sub: subSteuerberatung, final: true},
		{name: "tax software at Amazon only a hint", in: ruleInput{MerchantNorm: "amazon.de", Desc: "WISO Steuer 2026 Download"},
			cat: LineUnclassified, hint: subSteuerberatung},
		{name: "TK Maxx never insurance", in: ruleInput{MerchantNorm: "tk-maxx", Desc: "Jacke"}, cat: LineNone, sub: "none", final: true},
		{name: "union fee booking", in: ruleInput{MerchantNorm: "ver-di", Desc: "Mitgliedsbeitrag", Union: true},
			cat: LineGewerkschaft, sub: "union", final: true, classify: ruleUnion},
		{name: "Rundfunkbeitrag", in: ruleInput{MerchantNorm: "ard-zdf-deutschlandradio-beitragsservice", Desc: "Rundfunkbeitrag"}, cat: LineNone, sub: "none", final: true},
		{name: "IKEA chair hint", in: ruleInput{MerchantNorm: "ikea", Desc: "Bürostuhl Markus"}, cat: LineUnclassified, hint: "furniture"},
		{name: "IKEA assembly service", in: ruleInput{MerchantNorm: "ikea", Desc: "Aufbauservice Küche"}, cat: LineUnclassified, hint: "service_labour"},
		{name: "Zalando hoodie", in: ruleInput{MerchantNorm: "zalando-se", Desc: "Hoodie"}, cat: LineNone, sub: "clothing", final: true},
		{name: "Uber", in: ruleInput{MerchantNorm: "uber", Desc: "Fahrt"}, cat: LineNone, sub: "none", final: true},
		{name: "Uber Eats", in: ruleInput{MerchantNorm: "uber-eats", Desc: "Pizza"}, cat: LineNone, sub: "none", final: true},
		{name: "Bahn private", in: ruleInput{MerchantNorm: "deutsche-bahn", Desc: "ICE Berlin-Hamburg"}, cat: LineNone, sub: "none", final: true},
		{name: "Bahn business to LLM", in: ruleInput{MerchantNorm: "deutsche-bahn", Desc: "BahnCard Business 25"}, cat: LineUnclassified},
		{name: "Temu to LLM", in: ruleInput{MerchantNorm: "temu", Desc: "Kabel"}, cat: LineUnclassified},
		{name: "Netflix", in: ruleInput{MerchantNorm: "netflix", Desc: "Abo"}, cat: LineNone, sub: "none", final: true},
		{name: "unknown merchant to LLM", in: ruleInput{MerchantNorm: "some-shop", Desc: "Thing"}, cat: LineUnclassified},
		{name: "pref ignore beats table", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Monitor", Pref: ignore}, cat: LineNone,
			sub: "none", final: true, classify: classifierPref},
		{name: "pref classify", in: ruleInput{MerchantNorm: "hetzner", Desc: "Server", Pref: classify}, cat: LineWKOther,
			sub: "other", final: true, classify: classifierPref},
		{name: "pref classify never makes groceries deductible", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Bio Kaffee 1kg",
			Pref: classify}, cat: LineNone, sub: "none", final: true, classify: ruleKeyword},
		{name: "pref classify never makes a voucher deductible", in: ruleInput{MerchantNorm: "amazon.de", Desc: "Amazon Geschenkkarte",
			Pref: classify}, cat: LineNone, sub: "voucher", final: true, classify: ruleVoucher},
		{name: "tag werbungskosten constrains", in: ruleInput{MerchantNorm: "some-shop", Desc: "Thing", TaxTags: []string{"werbungskosten"}},
			cat: LineUnclassified},
		{name: "tag spende", in: ruleInput{MerchantNorm: "aerzte-ohne-grenzen", Desc: "Spende", TaxTags: []string{"spende"}},
			cat: LineSpende, sub: "donation", final: true, classify: ruleTag},
		{name: "tag handwerker", in: ruleInput{MerchantNorm: "malermeister", Desc: "Malerarbeiten", TaxTags: []string{"handwerker_35a"}},
			cat: LineHandwerker, sub: "service_labour", final: true, classify: ruleTag},
		{name: "difference line", in: ruleInput{MerchantNorm: "amazon.de", Desc: differenceDescription, LineNo: differenceLineNo},
			cat: LineNone, sub: "none", final: true, classify: ruleDifference},
		{name: "in subscription", in: ruleInput{MerchantNorm: "telekom", Desc: "Rechnung", InSubscription: true},
			cat: LineNone, sub: "none", final: true, classify: ruleSubscription, note: "in_subscription"},
		{name: "in subscription beats a bulk-accept preference", in: ruleInput{MerchantNorm: "vodafone", Desc: "Kabel Internet",
			InSubscription: true, Pref: classify}, cat: LineNone, sub: "none", final: true, classify: ruleSubscription, note: "in_subscription"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := classifyDeterministic(c.in)
			if r.Final != c.final {
				t.Fatalf("final = %v, want %v (%+v)", r.Final, c.final, r)
			}
			got := r.Class.Category
			if !r.Final {
				got = LineUnclassified
			}
			if got != c.cat {
				t.Errorf("category %q, want %q", got, c.cat)
			}
			if c.final && r.Class.Subcategory != c.sub {
				t.Errorf("subcategory %q, want %q", r.Class.Subcategory, c.sub)
			}
			if c.hint != "" && r.Hint != c.hint {
				t.Errorf("hint %q, want %q", r.Hint, c.hint)
			}
			if c.classify != "" && r.Class.Classifier != c.classify {
				t.Errorf("classifier %q, want %q", r.Class.Classifier, c.classify)
			}
			if c.note != "" && r.Note != c.note {
				t.Errorf("note %q, want %q", r.Note, c.note)
			}
			if r.Final && (r.Class.Confidence == nil || r.Class.Version != classVersion) {
				t.Errorf("final class lacks confidence/version: %+v", r.Class)
			}
			if r.Final && r.Class.Classifier == "" {
				t.Error("final class lacks a classifier")
			}
		})
	}
	if r := classifyDeterministic(ruleInput{MerchantNorm: "x", Desc: "y", TaxTags: []string{"werbungskosten"}}); r.Constraint != constraintWK {
		t.Errorf("werbungskosten tag must constrain the LLM to wk.*: %+v", r)
	}
}

func TestInsurerRouting(t *testing.T) {
	yes := []string{"Getsafe Digital GmbH", "ARAG Rechtsschutz", "BARMER", "HUK-COBURG", "Allianz Versicherungs-AG",
		"ADAC Versicherung AG", "AOK Nordost"}
	no := []string{"TK Maxx", "ADAC e.V.", "Rundfunkbeitrag", "Amazon.de", "REWE", "Fitnessstudio Mitgliedsbeitrag"}
	for _, n := range yes {
		if !isInsurer(n) {
			t.Errorf("%q should be an insurer", n)
		}
	}
	for _, n := range no {
		if isInsurer(n) {
			t.Errorf("%q is no insurer", n)
		}
	}
}

func TestIntermediarySettlement(t *testing.T) {
	cases := []struct {
		o    Outflow
		want bool
	}{
		{Outflow{AccountKind: AccountBank, MerchantKey: "klarna", Name: "Klarna Bank AB", Amount: dec("-487")}, true},
		{Outflow{AccountKind: AccountKlarna, MerchantKey: "amazon", Name: "Amazon", Amount: dec("-487")}, false},
		{Outflow{AccountKind: AccountBank, MerchantKey: "paypal", Name: "PayPal Europe", Purpose: "Ihr Einkauf bei Thalia", Amount: dec("-20")}, false},
		{Outflow{AccountKind: AccountBank, MerchantKey: "paypal", Name: "PayPal Europe", Purpose: "1234 PP.5678.PP", Amount: dec("-20")}, true},
		{Outflow{AccountKind: AccountBank, MerchantKey: "thalia", Name: "Thalia", Amount: dec("-20")}, false},
	}
	for i, c := range cases {
		if got := isIntermediarySettlement(c.o); got != c.want {
			t.Errorf("%d: %v, want %v", i, got, c.want)
		}
	}
}
