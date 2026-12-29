package finance

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestNormalizeMerchant(t *testing.T) {
	tests := []struct {
		counterparty, purpose string
		key, name             string
		ok                    bool
	}{
		{"REWE Markt GmbH//Berlin/DE", "", "rewe", "REWE", true},
		{"VISA REWE SAGT DANKE 4711", "", "rewe", "REWE", true},
		{"AMZN Mktp DE*1A2B3C", "", "amazon", "Amazon", true},
		{"PayPal Europe S.a.r.l. et Cie S.C.A", "1234567 PP.1234.PP . Ihr Einkauf bei Thalia Buecher, Artikel", "thalia", "Thalia", true},
		{"PayPal Europe S.a.r.l. et Cie S.C.A", "Abbuchung", "paypal", "PayPal", true},
		{"SumUp *Cafe Luna", "", "cafe luna", "Cafe Luna", true},
		{"Malermeister Krüger", "", "malermeister krueger", "Malermeister Krüger", true},
		{"Bäckerei Schmidt GmbH & Co. KG Filiale 12 Hamburg", "", "baeckerei schmidt", "Bäckerei Schmidt", true},
		{"", "Kartenzahlung NETFLIX.COM", "netflix", "Netflix", true},
		{"OBIKE GmbH", "", "obike", "OBIKE", true},
		{"", "", "", "", false},
		{"*", "", "", "", false},
	}
	for _, tc := range tests {
		m, ok := normalizeMerchant(tc.counterparty, tc.purpose)
		if ok != tc.ok || m.Key != tc.key || m.Name != tc.name {
			t.Errorf("normalizeMerchant(%q, %q) = %+v %v, want %s/%s", tc.counterparty, tc.purpose, m, ok, tc.key, tc.name)
		}
	}
}

func TestMerchantKey(t *testing.T) {
	tests := map[string]string{"Müller": "mueller", "H&M": "h&m", "  1&1 Telecom ": "1&1 telecom", "McDonald's": "mcdonald s", "---": ""}
	for in, want := range tests {
		if got := merchantKey(in); got != want {
			t.Errorf("merchantKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRuleMatches(t *testing.T) {
	c := candidate{Counterparty: "Telekom Deutschland GmbH", Purpose: "Rechnung 11/2026", CounterpartyIBAN: "DE02120300000000202051",
		CreditorID: "de12zzz00000012345", Merchant: Merchant{Key: "telekom", Name: "Telekom"}, HasMerchant: true}
	tests := []struct {
		r    Rule
		want bool
	}{
		{Rule{Field: FieldMerchant, Op: OpEquals, Value: "Telekom"}, true},
		{Rule{Field: FieldMerchant, Op: OpEquals, Value: "Vodafone"}, false},
		{Rule{Field: FieldCounterparty, Op: OpContains, Value: "telekom"}, true},
		{Rule{Field: FieldCounterparty, Op: OpEquals, Value: "telekom"}, false},
		{Rule{Field: FieldPurpose, Op: OpContains, Value: "RECHNUNG"}, true},
		{Rule{Field: FieldIBAN, Op: OpEquals, Value: "DE02 1203 0000 0000 2020 51"}, true},
		{Rule{Field: FieldCreditorID, Op: OpEquals, Value: "DE12ZZZ00000012345"}, true},
		{Rule{Field: "nope", Op: OpEquals, Value: "x"}, false},
	}
	for _, tc := range tests {
		if got := tc.r.matches(c); got != tc.want {
			t.Errorf("%+v matches = %v", tc.r, got)
		}
	}
}

func TestOrderRules(t *testing.T) {
	me, spouse := uuid.New(), uuid.New()
	rules := []Rule{
		{OwnerID: spouse, Op: OpEquals, Value: "a"},
		{OwnerID: me, Op: OpContains, Value: "longer value"},
		{OwnerID: me, Op: OpContains, Value: "short"},
		{OwnerID: me, Op: OpEquals, Value: "x"},
	}
	got := orderRules(rules, me)
	want := []string{"x", "longer value", "short", "a"}
	for i, r := range got {
		if r.Value != want[i] {
			t.Fatalf("order = %v", got)
		}
	}
}

func TestDedupeHashes(t *testing.T) {
	acct := uuid.New()
	a := raw("2026-11-18", "-3.50", "Cafe", "Kartenzahlung  girocard")
	b := raw("2026-11-18", "-3.5", "Café (other spelling)", "KARTENZAHLUNG girocard")
	c := raw("2026-11-18", "-3.50", "Cafe", "Kartenzahlung girocard")
	c.CounterpartyIBAN = "DE02120300000000202051"
	h := dedupeHashes(acct, []RawTransaction{a, b, c})
	if h[0] == h[1] {
		t.Fatal("the second identical booking of a batch must get its own hash")
	}
	if h2 := dedupeHashes(acct, []RawTransaction{b}); h2[0] != h[0] {
		t.Error("purpose spacing/case or counterparty spelling changed the hash")
	}
	if h[2] == h[0] || h[2] == h[1] {
		t.Error("counterparty IBAN must be part of the hash")
	}
	if dedupeHashes(uuid.New(), []RawTransaction{a})[0] == h[0] {
		t.Error("the account must be part of the hash")
	}
	if again := dedupeHashes(acct, []RawTransaction{a, b, c}); again[1] != h[1] {
		t.Error("re-importing the batch must give the same hashes")
	}
	_ = decimal.Zero
}

func TestCategories(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range Categories {
		if seen[c.Key] {
			t.Errorf("duplicate key %s", c.Key)
		}
		seen[c.Key] = true
		if c.Parent != "" && !seen[c.Parent] {
			t.Errorf("%s comes before its parent", c.Key)
		}
		if c.DE == "" || c.RU == "" || c.EN == "" {
			t.Errorf("%s lacks a name", c.Key)
		}
		if c.TaxTag != "" && !c.TaxTag.Valid() {
			t.Errorf("%s has tag %q", c.Key, c.TaxTag)
		}
	}
	for _, k := range merchantDirectory() {
		if _, ok := LookupCategory(k.category); !ok {
			t.Errorf("merchant %s maps to unknown %s", k.name, k.category)
		}
	}
	for _, k := range keywordRules() {
		if _, ok := LookupCategory(k.category); !ok {
			t.Errorf("keyword rule maps to unknown %s", k.category)
		}
	}
	if DefaultTaxTag("donations.charity") != TagSpende || DefaultTaxTag("housing.rent") != "" {
		t.Error("default tax tags")
	}
	if DefaultTaxTag("insurance.health") != TagVorsorge || DefaultTaxTag("donations") != TagSpende || DefaultTaxTag("nope") != "" {
		t.Error("default tax tags of children and parents")
	}
}
