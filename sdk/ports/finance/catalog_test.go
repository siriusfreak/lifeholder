package finance

import (
	"slices"
	"strings"
	"testing"
)

const head = "schema: 1\nversion: 2026-12-26\nsource: {label: test}\n"

func TestDayLayout(t *testing.T) {
	for in, want := range map[string]string{"DD.MM.YYYY": "02.01.2006", "DD.MM.YY": "02.01.06", "YYYY-MM-DD": "2006-01-02",
		"MM/DD/YYYY": "01/02/2006", "MM/DD/YY": "01/02/06", "DD-MM-YYYY": "02-01-2006"} {
		if got, ok := DayLayout(in); !ok || got != want {
			t.Errorf("DayLayout(%s) = %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "DD.MM", "DD.DD.YYYY", "D.M.YYYY", "02.01.2006", "DD MM YYYY", "YYYY.YY.MM"} {
		if _, ok := DayLayout(bad); ok {
			t.Errorf("DayLayout(%q) is a layout", bad)
		}
	}
}

// The merchant catalogue: each consumer reads its sections, in the file's order or its precedence.
func TestMerchantsOrdered(t *testing.T) {
	f, err := MerchantsKind.Parse("m.yaml", []byte("catalog: merchants\n"+head+
		"precedence:\n  prices: [b, a]\n"+
		"entries:\n"+
		"  - {key: a, name: A, finance: {category: groceries.supermarket, match: [A]}, prices: {sells: goods, patterns: [a]}}\n"+
		"  - {key: b, name: B, prices: {sells: everyday, patterns: [b]}, subscriptions: {patterns: [b]}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	keys := func(consumer string) []string {
		var out []string
		for _, m := range f.Ordered(consumer) {
			out = append(out, m.Key)
		}
		return out
	}
	if !slices.Equal(keys(ConsumerFinance), []string{"a"}) || !slices.Equal(keys(ConsumerPrices), []string{"b", "a"}) ||
		!slices.Equal(keys(ConsumerSubscriptions), []string{"b"}) || keys(ConsumerReceipts) != nil {
		t.Errorf("finance %v, prices %v, subscriptions %v", keys(ConsumerFinance), keys(ConsumerPrices), keys(ConsumerSubscriptions))
	}
}

func TestCatalogueShapes(t *testing.T) {
	merchant := "catalog: merchants\n" + head + "entries:\n  - {key: a, name: A, finance: {category: groceries.supermarket, match: [A]}}\n"
	csv := "catalog: bank_csv\n" + head + "entries:\n  - {key: x, bank: X, separators: [\";\"], decimal: comma, dates: [DD.MM.YYYY], " +
		"signatures: [[A, B]], columns: {booking: [A], amount: [B]}}\n"
	mt := "catalog: mt940_dialects\n" + head + "entries:\n  - {key: dk, name: DK, details: {code_digits: 3, subfield: \"?\", " +
		"purpose: [\"20\"], name: [\"32\"], iban: [\"31\"], booking_text: [\"00\"]}, keywords: [SVWZ], fields: {purpose: SVWZ}, " +
		"account: {country: DE, bank_code: 8, account: 10}}\n"
	cats := "catalog: finance_categories\n" + head + "entries:\n  - {key: housing, label: Wohnen, tax_tag: vorsorge}\n"
	rules := "catalog: booking_rules\n" + head + "entries:\n  - {key: c, codes: [\"153\"], direction: credit, category: income.salary, " +
		"confidence: 0.95, reason: salary_code}\n"
	parse := func(data string) error {
		var err error
		switch {
		case strings.HasPrefix(data, "catalog: merchants"):
			_, err = MerchantsKind.Parse("f.yaml", []byte(data))
		case strings.HasPrefix(data, "catalog: bank_csv"):
			_, err = BankCSVKind.Parse("f.yaml", []byte(data))
		case strings.HasPrefix(data, "catalog: mt940"):
			_, err = MT940Kind.Parse("f.yaml", []byte(data))
		case strings.HasPrefix(data, "catalog: finance_categories"):
			_, err = CategoriesKind.Parse("f.yaml", []byte(data))
		default:
			_, err = BookingRulesKind.Parse("f.yaml", []byte(data))
		}
		return err
	}
	for _, good := range []string{merchant, csv, mt, cats, rules} {
		if err := parse(good); err != nil {
			t.Fatalf("%s: %v", good, err)
		}
	}
	for _, tc := range []struct{ name, data, want string }{
		{"no section", strings.Replace(merchant, ", finance: {category: groceries.supermarket, match: [A]}", "", 1), `entry "a": has no section`},
		{"lower-case match", strings.Replace(merchant, "match: [A]", "match: [a]", 1), `"a" is not an upper-case token`},
		{"dated merchant", strings.Replace(merchant, "{key: a,", "{key: a, valid_from: 2026-01-01,", 1), "is not dated"},
		{"sells", strings.Replace(merchant, "finance: {category: groceries.supermarket, match: [A]}", "prices: {sells: food, patterns: [a]}", 1),
			`sells "food"`},
		{"unfolded pattern", strings.Replace(merchant, "finance: {category: groceries.supermarket, match: [A]}",
			"subscriptions: {patterns: [\"A  b\"]}", 1), `"A  b" is not folded`},
		{"precedence of another consumer", strings.Replace(merchant, "entries:", "precedence: {prices: [a]}\nentries:", 1),
			`precedence prices: "a" has no prices section`},
		{"precedence missing a key", strings.Replace(merchant, "entries:", "precedence: {finance: []}\nentries:", 1),
			`precedence finance: "a" is missing`},
		{"precedence consumer", strings.Replace(merchant, "entries:", "precedence: {shops: [a]}\nentries:", 1), `"shops" is not a consumer`},
		{"separator", strings.Replace(csv, `[";"]`, `[";;"]`, 1), `separator ";;" is not one character`},
		{"decimal", strings.Replace(csv, "decimal: comma", "decimal: point", 1), `decimal "point"`},
		{"date", strings.Replace(csv, "[DD.MM.YYYY]", "[02.01.2006]", 1), `date "02.01.2006" is not a day layout`},
		{"column", strings.Replace(csv, "amount: [B]", "amount: [B], saldo: [C]", 1), `columns: "saldo" is not a column`},
		{"no amount", strings.Replace(csv, ", amount: [B]", "", 1), "amount and booking are required"},
		{"booked without status", strings.Replace(csv, "columns:", "booked: [Gebucht], columns:", 1), "need a status column"},
		{"weak without hints", strings.Replace(csv, "signatures:", "weak_signatures: [[A]], signatures:", 1), "need filename_hints"},
		{"subfield", strings.Replace(mt, `purpose: ["20"]`, `purpose: ["2"]`, 1), `subfield "2" is not two digits`},
		{"field keyword", strings.Replace(mt, "{purpose: SVWZ}", "{purpose: EREF}", 1), `reads "EREF", which is not among the keywords`},
		{"account", strings.Replace(mt, "country: DE", "country: Germany", 1), `country "Germany"`},
		{"category key", strings.Replace(cats, "key: housing", "key: housing.rent.cold", 1), "is not a category key"},
		{"tag", strings.Replace(cats, "vorsorge", "Vorsorge", 1), `tax_tag "Vorsorge"`},
		{"names", strings.Replace(cats, "tax_tag: vorsorge", "names: {nl: Wonen}", 1), "English and Russian names only"},
		{"two kinds of rule", strings.Replace(rules, `codes: ["153"]`, `codes: ["153"], words: [lohn]`, 1), "exactly one of"},
		{"reason", strings.Replace(rules, "salary_code", "payday", 1), `reason "payday"`},
		{"code", strings.Replace(rules, `"153"`, `"15"`, 1), `code "15"`},
		{"confidence", strings.Replace(rules, "0.95", "1.5", 1), "confidence 1.5"},
		{"union regexp", "catalog: booking_rules\n" + head + "entries:\n  - {key: u, union: {names: \"(\"}, direction: debit, " +
			"category: work.union, confidence: 0.85}\n", "union: error parsing regexp"},
	} {
		err := parse(tc.data)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "f.yaml: ") {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}
