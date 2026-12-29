package finance

import (
	"testing"
)

func TestSkipRows(t *testing.T) {
	raws := []RawTransaction{raw("2026-11-01", "-1", "A", ""), raw("2026-11-02", "-2", "B", ""), raw("2026-11-03", "-3", "C", "")}
	got, err := skipRows(raws, []int{1})
	if err != nil || len(got) != 2 || got[1].Counterparty != "C" {
		t.Fatalf("skip = %+v %v", got, err)
	}
	if _, err := skipRows(raws, []int{3}); err == nil {
		t.Fatal("out of range accepted")
	}
}

func TestScopeKeyOf(t *testing.T) {
	k, ok := scopeKeyOf(Transaction{MerchantKey: "rewe", MerchantName: "REWE", Counterparty: "REWE Markt GmbH"})
	if !ok || k.Field != FieldMerchant || k.Value != "rewe" || k.Label != "REWE" || k.Intermediary {
		t.Fatalf("merchant key = %+v", k)
	}
	k, ok = scopeKeyOf(Transaction{MerchantKey: "paypal", Counterparty: "PayPal Europe"})
	if !ok || !k.Intermediary {
		t.Fatalf("intermediary = %+v", k)
	}
	k, ok = scopeKeyOf(Transaction{Counterparty: "Malermeister Krüger"})
	if !ok || k.Field != FieldCounterparty || k.Value != "Malermeister Krüger" {
		t.Fatalf("counterparty = %+v", k)
	}
	if _, ok := scopeKeyOf(Transaction{}); ok {
		t.Fatal("nameless booking has a key")
	}
	n := noAutoSet{{Field: FieldMerchant, Op: OpEquals, Value: "rewe"}, {Field: FieldCounterparty, Op: OpEquals, Value: "Anna B"}}
	if !n.blocks(candidate{Merchant: Merchant{Key: "rewe"}, HasMerchant: true}) || !n.blocks(candidate{Counterparty: "anna b"}) ||
		n.blocks(candidate{Counterparty: "Anna Beispiel"}) {
		t.Fatal("noauto matching")
	}
}
