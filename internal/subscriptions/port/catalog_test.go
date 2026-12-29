package port

import (
	"strings"
	"testing"
)

func TestRulesShapes(t *testing.T) {
	good := "catalog: subscription_rules\nschema: 1\nversion: 2026-12-26\nsource: {label: test}\n" +
		"categories:\n  - {key: rent, category: rent, pattern: '\\bmiete\\b'}\n" +
		"tax_hints:\n  - {key: vorsorge.insurance, category: insurance, kind: vorsorge, share: \"1\", unless: [hausrat]}\n" +
		"payroll:\n  - {key: gkv, pattern: '\\baok\\b', not: '\\baoki\\b'}\n"
	f, err := RulesKind.Parse("f.yaml", []byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Categories) != 1 || len(f.TaxHints) != 1 || len(f.Payroll) != 1 || len(f.CatalogEntries()) != 3 {
		t.Fatalf("%+v", f)
	}
	for _, tc := range []struct{ name, data, want string }{
		{"key shared by two lists", strings.Replace(good, "key: gkv", "key: rent", 1), `entry "rent": duplicate key`},
		{"pattern", strings.Replace(good, `'\bmiete\b'`, `'('`, 1), "pattern: error parsing regexp"},
		{"kind", strings.Replace(good, "kind: vorsorge", "kind: sonderausgaben", 1), `kind "sonderausgaben"`},
		{"share", strings.Replace(good, `share: "1"`, `share: "20"`, 1), `share "20" is not in (0, 1]`},
		{"unless", strings.Replace(good, "[hausrat]", "[Hausrat]", 1), `"Hausrat" is not lower case`},
		{"category", strings.Replace(good, "category: rent", "category: Rent", 1), `category "Rent"`},
		{"dated", strings.Replace(good, "{key: gkv,", "{key: gkv, valid_to: 2026-12-31,", 1), "is not dated"},
	} {
		if _, err := RulesKind.Parse("f.yaml", []byte(tc.data)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}
