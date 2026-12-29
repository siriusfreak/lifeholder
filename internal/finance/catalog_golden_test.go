package finance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

var updateGolden = flag.Bool("update", false, "rewrite the German catalogue golden (testdata/german_catalog.golden.json)")

// germanGolden records what finance makes of the German catalogues: for every name of the four
// former Go tables and of the subscription and union rules (the golden's keys are its corpus), the
// merchant normalisation, the directory, the receipt alias group, the institution, the account
// kind, the keyword, code, union and card-settlement rules; every category's labels and tax tags;
// and a digest of each statement fixture as DefaultImporters reads it. It was recorded from the Go
// tables before they moved into packs/de (K6), so it proves the YAML reproduces them; an edit of the
// German data that changes an answer changes the golden (-update), and the diff is its review.
const germanGolden = "testdata/german_catalog.golden.json"

func catalogAnswers(t *testing.T, in string) map[string]string {
	t.Helper()
	o := map[string]string{}
	put := func(k, v string) {
		if v != "" {
			o[k] = v
		}
	}
	rule := func(s string, amt int64, code string) string {
		d, why, word, ok := codeOrKeywordRule(candidate{Amount: decimal.NewFromInt(amt), Counterparty: s, BankTxCode: code})
		if !ok {
			return ""
		}
		return fmt.Sprintf("%s|%s|%s|%v", d.Category, why, word, d.Confidence)
	}
	switch kind, s, _ := strings.Cut(in, ":"); kind {
	case "category":
		c, ok := LookupCategory(s)
		if !ok {
			t.Errorf("category %s is gone", s)
			return o
		}
		put("cat", fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s", c.Parent, c.Kind, c.DE, c.RU, c.EN, c.TaxTag, DefaultTaxTag(s)))
	case "code":
		put("debit", rule("x", -10, s))
		put("credit", rule("x", 10, s))
	case "creditor":
		put("paypal", fmt.Sprint(creditorNames(s, "paypal")))
	case "file":
		data, err := statementFixture(t, s)
		if err != nil {
			t.Error(err)
			return o
		}
		imp, err := DefaultImporters().Pick(s, data)
		if err != nil {
			put("error", err.Error())
			return o
		}
		st, err := imp.Parse(data)
		if err != nil {
			put("error", err.Error())
			return o
		}
		j, _ := json.Marshal(st)
		sum := sha256.Sum256(j)
		put("format", imp.Format())
		put("statement", hex.EncodeToString(sum[:8]))
	case "name":
		if m, ok := normalizeMerchant(s, ""); ok {
			put("norm", m.Key+"|"+m.Name)
		}
		if m, ok := normalizeMerchant("PayPal (Europe) S.a.r.l. et Cie, S.C.A.", "Ihr Einkauf bei "+s); ok {
			put("normpp", m.Key+"|"+m.Name)
		}
		if k, ok := lookupDirectory(s); ok {
			put("dir", k.name+"|"+k.category)
		}
		if c, ok := directoryCategory(merchantKey(s)); ok {
			put("dircat", c)
		}
		if g := aliasGroupOf(s); g != nil {
			put("alias", g.key)
		}
		if in, ok := institutionOf(s); ok {
			put("inst", fmt.Sprintf("%s|%s|%v", in.key, in.kind, in.card))
		}
		put("kind", string(guessKind(s, "", "", "")))
		put("debit", rule(s, -10, ""))
		put("credit", rule(s, 10, ""))
		if d, ok := unionRule(candidate{Amount: decimal.NewFromInt(-5), Counterparty: s}); ok {
			put("union", d.Category)
		}
		if d, ok := unionRule(candidate{Amount: decimal.NewFromInt(-5), Counterparty: s, Purpose: "Mitgliedsbeitrag"}); ok {
			put("union_member", d.Category)
		}
		if d, ok := cardSettlementRule(candidate{Amount: decimal.NewFromInt(-5), Counterparty: s}, map[string]bool{}); ok {
			put("card", d.Category)
		}
	default:
		t.Errorf("golden key %q has no kind (name:, category:, code:, creditor:, file:)", in)
	}
	return o
}

// statementFixture is a statement file of the module's tests.
func statementFixture(t *testing.T, name string) ([]byte, error) {
	switch name {
	case "dkb.csv":
		return []byte(dkbCSV), nil
	case "dkb-overlap.csv":
		return []byte(dkbCSVOverlap), nil
	case "ing.csv":
		return win1252(t, ingCSV), nil
	case "n26.csv":
		return []byte(n26CSV), nil
	case "sparkasse.csv":
		return []byte(sparkasseCSV), nil
	case "commerzbank.csv":
		return []byte(commerzbankCSV), nil
	case "umsatz.sta":
		return []byte(mt940), nil
	case "amex.csv":
		return []byte(amexCSV), nil
	}
	return os.ReadFile("testdata/" + name)
}

func TestGermanCatalogGolden(t *testing.T) {
	raw, err := os.ReadFile(germanGolden)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) < 900 {
		t.Fatalf("the golden has %d keys", len(want))
	}
	got := make(map[string]map[string]string, len(want))
	for in := range want {
		got[in] = catalogAnswers(t, in)
	}
	if *updateGolden {
		writeGolden(t, germanGolden, got)
		return
	}
	keys := slices.Sorted(func(yield func(string) bool) {
		for k := range want {
			if !yield(k) {
				return
			}
		}
	})
	n := 0
	for _, in := range keys {
		for _, f := range slices.Sorted(func(yield func(string) bool) {
			seen := map[string]bool{}
			for k := range want[in] {
				seen[k] = true
				if !yield(k) {
					return
				}
			}
			for k := range got[in] {
				if !seen[k] && !yield(k) {
					return
				}
			}
		}) {
			if want[in][f] != got[in][f] {
				if n++; n <= 20 {
					t.Errorf("%s %s = %q, golden %q", in, f, got[in][f], want[in][f])
				}
			}
		}
	}
	if n > 20 {
		t.Errorf("... %d differences in all (go test -run TestGermanCatalogGolden -update rewrites the golden)", n)
	}
}

// writeGolden writes answers one key per line, sorted, so a change reads as a line diff.
func writeGolden(t *testing.T, path string, answers map[string]map[string]string) {
	t.Helper()
	keys := make([]string, 0, len(answers))
	for k := range answers {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var b strings.Builder
	b.WriteString("{\n")
	for i, k := range keys {
		kj, _ := json.Marshal(k)
		vj, _ := json.Marshal(answers[k])
		fmt.Fprintf(&b, "%s: %s", kj, vj)
		if i < len(keys)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("}\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}
