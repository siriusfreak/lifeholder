package inventory

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestBuildCandidates(t *testing.T) {
	owner := uuid.New()
	ext, orderID, orderDoc, receiptDoc, lineTV, lineFood, lineSpende := uuid.New(), uuid.New(), uuid.New(), uuid.New(),
		uuid.New(), uuid.New(), uuid.New()
	soloOrder, soloDoc, registerDoc := uuid.New(), uuid.New(), uuid.New()
	purchases := []SourcePurchase{{PurchaseID: uuid.New(), OwnerID: owner, Visibility: "household", Merchant: "MediaMarkt",
		Day: day("2026-03-01"), Status: "paid", SharedPayment: true, DocumentIDs: []uuid.UUID{registerDoc},
		OrderExtractionIDs: []uuid.UUID{ext},
		Lines: []SourceLine{
			{LineID: lineTV, Description: "Samsung OLED TV 55\"", AmountEUR: decp("1299.00"), Category: "none"},
			{LineID: lineFood, Description: "HDMI Kabel", AmountEUR: decp("19.99"), Category: "none"},
			{LineID: lineSpende, Description: "Spende", AmountEUR: decp("100"), Category: "sa.spende"},
		}}}
	w := day("2028-03-01")
	orders := []SourceOrder{
		{OrderID: orderID, OwnerID: owner, Visibility: "private", Merchant: "MediaMarkt", Items: []string{"Samsung OLED"},
			Total: decp("1299"), Day: day("2026-03-02"), WarrantyUntil: &w, ExtractionID: &ext, DocumentID: &orderDoc},
		{OrderID: soloOrder, OwnerID: owner, Visibility: "private", Merchant: "Fahrrad XXL", Items: []string{"E-Bike City", "Schloss"},
			Total: decp("2400"), Day: day("2025-05-05")},
	}
	receipts := []SourceReceipt{
		{DocumentID: registerDoc, OwnerID: owner, Title: "Rechnung MediaMarkt", Total: decp("1299"), FirstItem: "Samsung"},
		{DocumentID: orderDoc, OwnerID: owner, Title: "Rechnung", Total: decp("1299")},
		{DocumentID: receiptDoc, OwnerID: owner, Visibility: "private", Title: "Quittung IKEA", Issuer: "IKEA",
			Total: decp("899"), FirstItem: "Sofa KIVIK", Items: 1, Day: dayp("2024-10-10")},
		{DocumentID: soloDoc, OwnerID: owner, Title: "Quittung Bäcker", Total: decp("4.20")},
	}
	got := buildCandidates(purchases, orders, receipts, map[string]bool{}, dec("50"))
	var keys []string
	for _, c := range got {
		keys = append(keys, c.Key)
	}
	want := []string{"tax_line:" + lineTV.String(), "order:" + soloOrder.String(), "document:" + receiptDoc.String()}
	if !slices.Equal(keys, want) {
		t.Fatalf("keys %v\nwant %v", keys, want)
	}
	tv := got[0]
	if tv.OrderID == nil || *tv.OrderID != orderID || tv.WarrantyUntil == nil || !tv.SharedPayment ||
		!slices.Equal(tv.DocumentIDs, []uuid.UUID{registerDoc, orderDoc}) || tv.Category != "electronics" {
		t.Errorf("tv candidate %+v", tv)
	}
	if got[1].Name != "E-Bike City …" || got[1].Category != "bike" {
		t.Errorf("order candidate %+v", got[1])
	}
	if got[2].Name != "Sofa KIVIK" || got[2].Category != "furniture" {
		t.Errorf("receipt candidate %+v", got[2])
	}
	// Already in the inventory: left out.
	again := buildCandidates(purchases, orders, receipts, map[string]bool{want[0]: true, want[2]: true}, dec("50"))
	if len(again) != 1 || again[0].Key != want[1] {
		t.Errorf("after import %+v", again)
	}
	// A quantity splits the price per piece.
	purchases[0].Lines = []SourceLine{{LineID: lineTV, Description: "Stuhl", Qty: decp("4"), AmountEUR: decp("400"), Category: "none"}}
	c := buildCandidates(purchases, nil, nil, nil, dec("50"))
	if len(c) != 1 || c[0].Quantity != 4 || !c[0].Price.Equal(decimal.NewFromInt(100)) {
		t.Errorf("qty %+v", c)
	}
}

// Review #1: an order or receipt imported before the payment built the register purchase keeps
// that purchase's lines out; an item's own lines do not hide the purchase's other lines.
func TestBuildCandidatesNoDoubleImport(t *testing.T) {
	owner, ext, orderID, doc, line1, line2 := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	purchases := []SourcePurchase{{PurchaseID: uuid.New(), OwnerID: owner, Visibility: "household", Merchant: "Otto",
		Day: day("2026-05-01"), Status: "paid", DocumentIDs: []uuid.UUID{doc}, OrderExtractionIDs: []uuid.UUID{ext},
		Lines: []SourceLine{
			{LineID: line1, Description: "Kühlschrank", AmountEUR: decp("899"), Category: "none"},
			{LineID: line2, Description: "Mikrowelle", AmountEUR: decp("149"), Category: "none"},
		}}}
	orders := []SourceOrder{{OrderID: orderID, OwnerID: owner, Merchant: "Otto", Total: decp("1048"), Day: day("2026-05-01"),
		ExtractionID: &ext}}
	receipts := []SourceReceipt{{DocumentID: doc, OwnerID: owner, Title: "Rechnung Otto", Total: decp("1048")}}
	keysOf := func(cs []Candidate) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Key)
		}
		return out
	}
	for name, have := range map[string]map[string]bool{
		"order first":   {"order:" + orderID.String(): true},
		"receipt first": {"document:" + doc.String(): true},
	} {
		if got := buildCandidates(purchases, orders, receipts, have, dec("50")); len(got) != 0 {
			t.Errorf("%s: offered again %v", name, keysOf(got))
		}
	}
	// The spouse's view: the order's mail id is not in their order list, the item records it.
	if got := buildCandidates(purchases, nil, receipts, map[string]bool{"order_mail:" + ext.String(): true}, dec("50")); len(got) != 0 {
		t.Errorf("spouse: offered again %v", keysOf(got))
	}
	// One line in: the other line stays; the order and the receipt (carried by the item) do not.
	have := map[string]bool{"tax_line:" + line1.String(): true, "via:order:" + orderID.String(): true,
		"via:document:" + doc.String(): true}
	if got := keysOf(buildCandidates(purchases, orders, receipts, have, dec("50"))); !slices.Equal(got, []string{"tax_line:" + line2.String()}) {
		t.Errorf("one line in: %v", got)
	}
	// Outside the register: an order carried by an item, or a receipt linked by an import, is not offered.
	if got := buildCandidates(nil, orders, receipts, map[string]bool{"via:order:" + orderID.String(): true,
		"via:document:" + doc.String(): true}, dec("50")); len(got) != 0 {
		t.Errorf("via: %v", keysOf(got))
	}
}

// Review #3: an order that went back whole is not offered; a partly returned one at what is left;
// its invoice is no receipt candidate either.
func TestBuildCandidatesReturnedOrders(t *testing.T) {
	owner, whole, part, unknown, inv := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	orders := []SourceOrder{
		{OrderID: whole, OwnerID: owner, Merchant: "Zalando", Items: []string{"Mantel"}, Total: decp("300"), Day: day("2026-04-01"),
			Returned: true, ReturnedEUR: decp("300"), DocumentID: &inv},
		{OrderID: part, OwnerID: owner, Merchant: "Otto", Items: []string{"Stuhl", "Tisch"}, Total: decp("500"), Day: day("2026-04-02"),
			Returned: true, ReturnedEUR: decp("120")},
		{OrderID: unknown, OwnerID: owner, Merchant: "Amazon", Items: []string{"Monitor"}, Total: decp("250"), Day: day("2026-04-03"),
			Returned: true},
	}
	receipts := []SourceReceipt{{DocumentID: inv, OwnerID: owner, Title: "Rechnung Zalando", Total: decp("300")}}
	got := buildCandidates(nil, orders, receipts, nil, dec("50"))
	if len(got) != 1 || got[0].SourceID != part || !got[0].Price.Equal(dec("380")) {
		t.Fatalf("returned orders: %+v", got)
	}
}

func TestGuessCategory(t *testing.T) {
	for name, want := range map[string]Category{"Apple MacBook Air": "computer", "Fahrradkette Shimano": "bike",
		"Goldkette 585": "jewellery", "Apple Watch SE": "electronics", "Kaffeevollautomat": "kitchen", "Druckerpapier": "computer",
		"Blumenvase": "other"} {
		if got := GuessCategory(name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

func TestItemInput(t *testing.T) {
	in, err := ItemInput{Name: "  Ring  ", Category: "jewellery"}.normalize()
	if err != nil || in.Name != "Ring" || !*in.Valuable || in.Quantity != 1 || in.Visibility != "household" {
		t.Fatalf("%+v %v", in, err)
	}
	for _, bad := range []ItemInput{{}, {Name: "x", Category: "car"}, {Name: "x", Quantity: 1000},
		{Name: "x", PurchasePrice: decp("-1")}, {Name: strings.Repeat("x", 201)}, {Name: "x", Visibility: "public"}} {
		if _, err := bad.normalize(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	it := Item{WarrantySource: WarrantyFromOrder, WarrantyUntil: dayp("2027-01-01")}
	in, _ = ItemInput{Name: "TV", WarrantyUntil: dayp("2027-01-01")}.normalize()
	in.apply(&it)
	if it.WarrantySource != WarrantyFromOrder {
		t.Error("unchanged dates must stay from the order")
	}
	in.WarrantyUntil = dayp("2028-01-01")
	in.apply(&it)
	if it.WarrantySource != WarrantyManual {
		t.Error("changed dates are manual")
	}
	// Cleared dates stay the person's (review #5): the order's dates must not come back.
	in.WarrantyUntil = nil
	in.apply(&it)
	if it.WarrantySource != WarrantyManual || it.WarrantyUntil != nil {
		t.Error("cleared dates are manual")
	}
	v := Item{Quantity: 2, PurchasePrice: decp("100"), ReplacementValue: decp("150")}
	if !v.Total().Equal(dec("300")) || v.WarrantyActive(day("2026-01-01")) {
		t.Errorf("total %s", v.Total())
	}
}

func TestFileName(t *testing.T) {
	if got := fileName(3, "receipt", "Rechnung März 2026.pdf", "application/pdf", 1); got != "003-beleg-1-Rechnung_M_rz_2026.pdf" {
		t.Errorf("%q", got)
	}
	if got := fileName(12, "photo", "", "image/png", 2); got != "012-foto-2.png" {
		t.Errorf("%q", got)
	}
	if got := deMoney(dec("1234567.5")); got != "1.234.567,50 €" {
		t.Errorf("%q", got)
	}
}
