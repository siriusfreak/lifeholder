package finance

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Without a pack (the core profile, or a household country no enabled pack serves) finance runs
// on the country-neutral catalogue: no merchant directory, institutions, statement profiles, MT940
// dialect or built-in booking rules, and the core category tree labelled in English without tax
// tags. CAMT.053 and plain MT940 still import (with no plugin's statement format either).
func TestNeutralCatalog(t *testing.T) {
	useCatalogsFor(t, nil)
	useFormatsFor(t)
	if len(merchantDirectory()) != 0 || len(merchantAliases()) != 0 || len(institutions()) != 0 || len(csvProfiles()) != 0 ||
		len(keywordRules()) != 0 || len(CatalogSources()) != 0 {
		t.Fatal("the neutral catalogue has German data")
	}
	if _, ok := lookupDirectory("REWE"); ok {
		t.Error("REWE is in the neutral directory")
	}
	if m, ok := normalizeMerchant("VISA REWE MARKT GMBH 1234 BERLIN", ""); !ok || m.Key != "rewe" || m.Name != "REWE" {
		t.Errorf("a merchant without a directory is its cleaned name: %+v %v", m, ok)
	}
	if _, ok := directoryCategory("rewe"); ok {
		t.Error("a directory category without a pack")
	}
	if g := aliasGroupOf("Amazon Web Services"); g != nil || merchantGroupKey("Amazon Web Services") == "aws" {
		t.Errorf("alias groups without a pack: %v %q", g, merchantGroupKey("Amazon Web Services"))
	}
	if _, ok := institutionOf("PayPal Europe"); ok || guessKind("PayPal", "", "", "") != KindChecking ||
		guessKind("", "Visa Kreditkarte", "", "") != KindCard {
		t.Error("institutions without a pack (the generic kind words stay)")
	}
	if creditorNames("LU96ZZZ0000000000000000058", "paypal") || len(creditorInstitutions) != 0 {
		t.Error("creditor ids without a pack")
	}
	for _, c := range []candidate{
		{Amount: decimal.NewFromInt(100), BankTxCode: "NMSC+153+9310"},
		{Amount: decimal.NewFromInt(-10), Counterparty: "Hausverwaltung", Purpose: "Miete 11/2026"},
	} {
		if d, _, _, ok := codeOrKeywordRule(c); ok {
			t.Errorf("a built-in rule without a pack: %+v", d)
		}
	}
	if _, ok := unionRule(candidate{Amount: decimal.NewFromInt(-5), Counterparty: "ver.di Mitgliedsbeitrag"}); ok {
		t.Error("the union rule without a pack")
	}

	// Categories: every key of the German tree, the English name as the label, no tax tag.
	if len(Categories) < 80 || !slices.ContainsFunc(Categories, func(c Category) bool { return c.Key == catReimbursement }) {
		t.Fatalf("%d categories, the stories run's missing?", len(Categories))
	}
	for _, c := range Categories {
		if c.DE != c.EN || c.TaxTag != "" || DefaultTaxTag(c.Key) != "" {
			t.Errorf("%s: label %q, tag %q", c.Key, c.DE, c.TaxTag)
		}
		if got, ok := LookupCategory(c.Key); !ok || got != c {
			t.Errorf("LookupCategory(%s) = %+v", c.Key, got)
		}
	}

	// Statements: CAMT.053 and MT940 only; MT940 :86: is the purpose text, :25: an IBAN only.
	is := DefaultImporters()
	if len(is) != 2 {
		t.Fatalf("importers %v", is)
	}
	if _, err := is.Pick("umsatz.csv", []byte(dkbCSV)); !errors.Is(err, ErrUnknownFormat) {
		t.Errorf("a DKB export without a pack: %v", err)
	}
	st, err := MT940{}.Parse([]byte(mt940))
	if err != nil {
		t.Fatal(err)
	}
	if st.IBAN != "" || len(st.Transactions) != 3 {
		t.Fatalf("statement %+v", st)
	}
	if tx := st.Transactions[0]; tx.Counterparty != "" || tx.BankTxCode != "MSC" ||
		!strings.HasPrefix(tx.Purpose, "106?00KARTENZAHLUNG?100931?20SVWZ+REWE") {
		t.Errorf("first booking %+v", tx)
	}
}

// The German catalogues: their sources and the installed parts.
func TestGermanCatalogInstalled(t *testing.T) {
	src := CatalogSources()
	for _, want := range []string{"merchants/merchants.yaml@", "finance/bank_csv.yaml@", "finance/mt940.yaml@",
		"finance/categories.yaml@", "finance/booking_rules.yaml@"} {
		if !slices.ContainsFunc(src, func(s string) bool { return strings.HasPrefix(s, want) }) {
			t.Errorf("sources %v lack %s", src, want)
		}
	}
	c := installedCatalog()
	if len(c.merchants) != 100 || len(c.aliases) != 26 || len(c.institutions) != 12 || len(c.profiles) != 6 ||
		len(c.xlsx) != 0 || c.mt940Key == "" || len(c.codeRules) != 3 || len(c.keywordRules) != 17 || len(c.unionRules) != 1 {
		t.Errorf("merchants %d, aliases %d, institutions %d, profiles %d (+%d xlsx), mt940 %v, rules %d/%d/%d",
			len(c.merchants), len(c.aliases), len(c.institutions), len(c.profiles), len(c.xlsx), c.mt940Key != "",
			len(c.codeRules), len(c.keywordRules), len(c.unionRules))
	}
	ids := make([]string, len(c.profiles))
	for i, p := range c.profiles {
		ids[i] = strings.TrimPrefix(p.Format(), "csv:") + string(p.(CSVImporter).Separator())
	}
	if want := []string{"dkb;", "dkb_legacy;", "ing;", "n26,", "sparkasse;", "commerzbank;"}; !slices.Equal(ids, want) {
		t.Errorf("profiles %v, want %v", ids, want)
	}
}

func loadCatalogs(t *testing.T, files map[string]string) (*catalog.Set, error) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, data := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return catalog.Kinds.Load(fsys, "")
}

// What refers to finance's own data is checked when the catalogues are installed: a refusal names
// the file and the entry and installs nothing.
func TestUseCatalogsRefuses(t *testing.T) {
	before := installedCatalog()
	const head = "schema: 1\nversion: 2026-12-26\nsource: {label: test}\nentries:\n"
	for _, tc := range []struct {
		name, file, data, want string
	}{
		{"unknown category", "m.yaml", "catalog: merchants\n" + head +
			"  - {key: x, name: X, finance: {category: groceries.nope, match: [X]}}\n",
			`m.yaml: entry "x": finance: category "groceries.nope" is not in the category tree`},
		{"unfolded spelling", "m.yaml", "catalog: merchants\n" + head +
			"  - {key: x, name: X, receipts: {spellings: [x.y]}}\n", `receipts: spelling "x.y" is not folded`},
		{"account kind", "m.yaml", "catalog: merchants\n" + head +
			"  - {key: x, name: X, institution: {words: [x], kind: depot}}\n", `institution: kind "depot" is not an account kind`},
		{"finish step", "b.yaml", "catalog: bank_csv\n" + head +
			"  - {key: x, bank: X, separators: [\";\"], decimal: comma, dates: [DD.MM.YYYY], signatures: [[A, B]], columns: {booking: [A], amount: [B]}, finish: magic}\n",
			`entry "x": finish "magic" is not a step of finance (it has none)`},
		{"rule category", "r.yaml", "catalog: booking_rules\n" + head +
			"  - {key: x, words: [x], direction: any, category: nope, confidence: 0.9}\n", `category "nope" is not in the category tree`},
		{"tag", "c.yaml", "catalog: finance_categories\n" + head + "  - {key: housing, label: Wohnen, tax_tag: zorgkosten}\n",
			`tax_tag "zorgkosten" is not a tax tag of finance`},
		{"added category without names", "c.yaml", "catalog: finance_categories\n" + head +
			"  - {key: housing.garden, label: Garten, kind: expense}\n", "it needs kind and names (en, ru)"},
		{"added child without its parent", "c.yaml", "catalog: finance_categories\n" + head +
			"  - {key: garden.tools, label: Werkzeug, kind: expense, names: {en: Tools, ru: Инструменты}}\n", `parent "garden" is not in the tree`},
		{"names of a core category", "c.yaml", "catalog: finance_categories\n" + head +
			"  - {key: housing, label: Wohnen, names: {en: Home}}\n", `entry "housing": names: the core tree names its categories`},
		{"kind of a core category", "c.yaml", "catalog: finance_categories\n" + head +
			"  - {key: housing, label: Wohnen, kind: income}\n", `kind income is not the core tree's expense`},
	} {
		set, err := loadCatalogs(t, map[string]string{tc.file: tc.data})
		if err != nil {
			t.Fatalf("%s: the file does not load: %v", tc.name, err)
		}
		if err := UseCatalogs(set); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
		if installedCatalog() != before {
			t.Fatalf("%s: a refused catalogue was installed", tc.name)
		}
	}
	// Two MT940 dialects in one installation.
	dialect := "catalog: mt940_dialects\n" + head + "  - {key: %s, name: X, details: {code_digits: 0, subfield: \"?\", purpose: [\"20\"], name: [], iban: [], booking_text: []}}\n"
	set, err := loadCatalogs(t, map[string]string{"a.yaml": strings.Replace(dialect, "%s", "a", 1),
		"b.yaml": strings.Replace(dialect, "%s", "b", 1)})
	if err != nil {
		t.Fatal(err)
	}
	if err := UseCatalogs(set); err == nil || !strings.Contains(err.Error(), "a second MT940 dialect") {
		t.Errorf("two dialects: %v", err)
	}
}

// A pack may add a category to the tree: after the core's, with its kind and names; and it labels
// and tags the core's.
func TestPackAddsCategory(t *testing.T) {
	set, err := loadCatalogs(t, map[string]string{"c.yaml": "catalog: finance_categories\nschema: 1\nversion: 2026-12-26\n" +
		"source: {label: test}\nentries:\n" +
		"  - {key: housing.garden, label: Tuin, kind: expense, tax_tag: \"nl:tuin\", names: {en: Garden, ru: Сад}}\n" +
		"  - {key: housing, label: Wonen}\n"})
	if err != nil {
		t.Fatal(err)
	}
	useCatalogsFor(t, set)
	last := Categories[len(Categories)-1]
	if last.Key != "housing.garden" || last.Parent != "housing" || last.Kind != KindExpense || last.DE != "Tuin" ||
		last.EN != "Garden" || last.RU != "Сад" || last.TaxTag != "nl:tuin" {
		t.Errorf("added %+v", last)
	}
	if c, _ := LookupCategory("housing"); c.DE != "Wonen" || c.EN != "Housing" || DefaultTaxTag("housing.garden") != "nl:tuin" {
		t.Errorf("housing %+v", c)
	}
	if c, _ := LookupCategory("housing.rent"); c.DE != "Rent" {
		t.Errorf("an unlabelled category takes its English name: %+v", c)
	}
}

// Installing the same catalogues again (every start does, so does each test server of a process)
// leaves the package variables other files read alone: a server reading them in another goroutine
// sees no write (go test -race).
func TestUseCatalogsAgain(t *testing.T) {
	set, err := germanCatalogs()
	if err != nil {
		t.Fatal(err)
	}
	first := &Categories[0]
	read := make(chan int)
	go func() {
		n := 0
		for range 200 {
			n += len(Categories) + len(creditorInstitutions)
		}
		read <- n
	}()
	if err := UseCatalogs(set); err != nil {
		t.Fatal(err)
	}
	if n := <-read; n == 0 {
		t.Error("no categories")
	}
	if &Categories[0] != first {
		t.Error("the same catalogues replaced Categories")
	}
}
