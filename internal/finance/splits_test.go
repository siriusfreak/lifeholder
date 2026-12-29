package finance

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

func amounts(ps []SplitPart) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Amount.StringFixed(2)
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestSuggestSplit(t *testing.T) {
	rate := func(s string) *decimal.Decimal { return decp(s) }
	tests := []struct {
		name      string
		amount    string
		items     []mailport.PayableItem
		want      []string
		remainder bool
		exceeds   bool
		netLines  int
	}{
		{"gross lines and a remainder (Pfand, discount)", "-30.00",
			[]mailport.PayableItem{{Desc: "Shampoo", Amount: decp("3.45")}, {Desc: "Druckerpapier", Amount: decp("19.95")},
				{Desc: "Ohne Preis"}, {Desc: "", Amount: decp("1")}},
			[]string{"-3.45", "-19.95", "-6.60"}, true, false, 0},
		{"exact lines: no remainder", "-23.40",
			[]mailport.PayableItem{{Desc: "Shampoo", Amount: decp("3.45")}, {Desc: "Druckerpapier", Amount: decp("19.95")}},
			[]string{"-3.45", "-19.95"}, false, false, 0},
		{"e-invoice net lines with their rates (19 % and 7 %)", "-130.90",
			[]mailport.PayableItem{{Desc: "Montage Arbeitszeit", Amount: decp("100.00"), Net: true, VATRate: rate("19")},
				{Desc: "Fachbuch", Amount: decp("10.00"), Net: true, VATRate: rate("7")}},
			[]string{"-119.00", "-10.70", "-1.20"}, true, false, 2},
		{"VAT rounding cent goes into the largest line", "-11.91",
			[]mailport.PayableItem{{Desc: "Kabel", Amount: decp("3.33"), Net: true, VATRate: rate("19")},
				{Desc: "Adapter", Amount: decp("6.67"), Net: true, VATRate: rate("19")}},
			[]string{"-3.96", "-7.95"}, false, false, 2},
		{"net lines without a rate share the total", "-119.00",
			[]mailport.PayableItem{{Desc: "Leistung A", Amount: decp("60"), Net: true}, {Desc: "Leistung B", Amount: decp("40"), Net: true}},
			[]string{"-71.40", "-47.60"}, false, false, 2},
		{"an order charged in parts: lines exceed the booking", "-20.00",
			[]mailport.PayableItem{{Desc: "Monitor", Amount: decp("149.00")}, {Desc: "Kabel", Amount: decp("9.99")}},
			[]string{"-149.00", "-9.99"}, false, true, 0},
		{"a discount line is money back in its part", "-9.00",
			[]mailport.PayableItem{{Desc: "Buch", Amount: decp("10.00")}, {Desc: "Rabatt", Amount: decp("-1.00")}},
			[]string{"-10.00", "1.00"}, false, false, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sg := suggestSplit(decimal.RequireFromString(tc.amount), tc.items, "shopping.other", nil)
			if got := amounts(sg.Parts); !equalStrings(got, tc.want) {
				t.Fatalf("parts = %v, want %v", got, tc.want)
			}
			last := sg.Parts[len(sg.Parts)-1]
			if last.Remainder != tc.remainder || sg.Exceeds != tc.exceeds || sg.NetLines != tc.netLines {
				t.Fatalf("remainder %v exceeds %v net %d", last.Remainder, sg.Exceeds, sg.NetLines)
			}
			if !tc.exceeds {
				if _, err := normalizeSplit(SplitInput{Parts: sg.Parts}, decimal.RequireFromString(tc.amount)); err != nil {
					t.Fatalf("the suggestion does not validate: %v", err)
				}
			}
		})
	}
}

func TestSuggestSplitCategories(t *testing.T) {
	items := []mailport.PayableItem{{Desc: "Hafermilch 1l", Amount: decp("1.99")}, {Desc: "Toner HP 305A", Amount: decp("49")},
		{Desc: "Kinderbuch Gruffalo", Amount: decp("12")}, {Desc: "Pfand", Amount: decp("0.25")},
		{Desc: "Mystery Box", Amount: decp("5")}, {Desc: "Lieblingskekse", Amount: decp("2")}}
	learnt := map[string]string{itemKey("LIEBLINGSKEKSE"): "groceries.bakery"}
	sg := suggestSplit(decimal.RequireFromString("-70.24"), items, "groceries.supermarket", learnt)
	want := []string{"groceries.supermarket", "work.equipment", "education.books", "groceries.supermarket",
		"groceries.supermarket", "groceries.bakery"}
	for i, w := range want {
		if sg.Parts[i].Category != w {
			t.Errorf("%s → %s, want %s", items[i].Desc, sg.Parts[i].Category, w)
		}
	}
	if sg.Parts[1].TaxTag != TagWerbungskosten || sg.Parts[0].ItemIndex != 0 || sg.Parts[5].ItemIndex != 5 {
		t.Fatalf("tags/indices: %+v", sg.Parts)
	}
}

func TestSuggestSplitLongReceipt(t *testing.T) {
	var items []mailport.PayableItem
	for range 80 {
		items = append(items, mailport.PayableItem{Desc: "Artikel", Amount: decp("1.00")})
	}
	sg := suggestSplit(decimal.RequireFromString("-85.00"), items, "groceries", nil)
	if len(sg.Parts) > maxSplitParts {
		t.Fatalf("%d parts", len(sg.Parts))
	}
	if _, err := normalizeSplit(SplitInput{Parts: sg.Parts}, decimal.RequireFromString("-85.00")); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeSplit(t *testing.T) {
	amount := decimal.RequireFromString("-10.00")
	in := SplitInput{Parts: []SplitPart{
		{Category: "work.equipment", Amount: decimal.RequireFromString("-6"), Label: "  Toner   HP ", ItemIndex: 1},
		{Category: "groceries", Amount: decimal.RequireFromString("-4"), Remainder: true, ItemIndex: -1}}}
	got, err := normalizeSplit(in, amount)
	if err != nil {
		t.Fatal(err)
	}
	if got.Source != SplitManual || got.Parts[0].Label != "Toner HP" || !got.Parts[0].Labelled || got.Parts[0].TaxTag != TagWerbungskosten ||
		got.Parts[1].TaxTag != "" || got.Parts[1].Labelled {
		t.Fatalf("normalised = %+v", got)
	}
	if mainPart(got.Parts) != 0 {
		t.Fatal("main part")
	}
	bad := in
	bad.Parts = append(bad.Parts[:1:1], SplitPart{Category: "groceries", Amount: decimal.RequireFromString("-4"), Remainder: true, ItemIndex: -1},
		SplitPart{Category: "groceries", Amount: decimal.RequireFromString("0.00"), Remainder: true, ItemIndex: -1})
	if _, err := normalizeSplit(bad, amount); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero part: %v", err)
	}
	if _, err := normalizeSplit(SplitInput{Parts: in.Parts, Source: SplitDocument}, amount); !errors.Is(err, ErrInvalid) {
		t.Fatalf("document without id: %v", err)
	}
	if _, err := normalizeSplit(SplitInput{Parts: in.Parts, Source: SplitDocument, SourceID: uuid.New()}, amount); err != nil {
		t.Fatalf("document: %v", err)
	}
	tagged := SplitInput{Parts: []SplitPart{{Category: "groceries", Amount: decimal.RequireFromString("-4"), TaxTag: "bogus", ItemIndex: -1},
		{Category: "groceries", Amount: decimal.RequireFromString("-6"), ItemIndex: -1}}}
	if _, err := normalizeSplit(tagged, amount); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad tag: %v", err)
	}
}

func TestSplitFallbackCategory(t *testing.T) {
	for _, tc := range []struct{ cur, prev, want string }{
		{"groceries.drugstore", "", "groceries.drugstore"},
		{"", "shopping.online", "shopping.online"},
		{"transfers.internal", "", splitFallback},
		{"other.misc", "", splitFallback},
		{"income.salary", "", splitFallback},
	} {
		if got := splitFallbackCategory(tc.cur, tc.prev); got != tc.want {
			t.Errorf("(%q, %q) = %s", tc.cur, tc.prev, got)
		}
	}
}
