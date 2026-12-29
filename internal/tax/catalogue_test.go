package tax

import (
	"slices"
	"testing"

	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

func keysOf(es []taxsys.Entry) []string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Key
	}
	return out
}

func sameSet[T ~string](t *testing.T, name string, got []string, want []T) {
	t.Helper()
	w := make([]string, len(want))
	for i, v := range want {
		w[i] = string(v)
	}
	g := slices.Clone(got)
	slices.Sort(g)
	slices.Sort(w)
	if !slices.Equal(g, w) {
		t.Errorf("%s: %v, the vocabulary has %v", name, g, w)
	}
}

// TestCatalogueGerman: every supported year's catalogue passes taxsys.Check in each language, and
// its lists are exactly the vocabularies the German system validates (vocab.go): the catalogue
// offers every value a German row may carry and nothing a write refuses.
func TestCatalogueGerman(t *testing.T) {
	sys := deSystem{}
	for _, yp := range sys.Years() {
		for _, loc := range []i18n.Locale{i18n.EN, i18n.RU, i18n.DE} {
			c, ok := taxsys.CatalogueOf(sys, yp.Year, loc)
			if !ok {
				t.Fatalf("%d: no catalogue", yp.Year)
			}
			if err := c.Check(sys); err != nil {
				t.Errorf("%d %s: %v", yp.Year, loc, err)
			}
			if c.ParamsVersion != deParamsVersion {
				t.Errorf("%d: params version %q", yp.Year, c.ParamsVersion)
			}
		}
	}
	if _, ok := taxsys.CatalogueOf(sys, 2019, i18n.EN); ok {
		t.Error("a catalogue for a year without parameters")
	}
	c, _ := taxsys.CatalogueOf(sys, 2025, i18n.EN)
	sameSet(t, "registers", keysOf(c.Registers), taxsys.Registers)
	sameSet(t, "categories", keysOf(c.Categories), storedCategories)
	sameSet(t, "forms", keysOf(c.Forms), storedForms)
	sameSet(t, "line categories", keysOf(c.LineCategories), purport.LineCategories)
	sameSet(t, "depreciations", keysOf(c.Depreciations), Depreciations)
	sameSet(t, "insurance types", keysOf(c.InsuranceTypes), InsuranceTypes)
	for key, want := range map[string][]string{"tax_class": TaxClasses, "state": States,
		"assessment": {"auto", "joint", "separate"}, "commute_mode": {"auto", "pauschale"}} {
		ch, ok := c.FindChoice(key)
		if !ok {
			t.Fatalf("no choice %s", key)
		}
		sameSet(t, "choice "+key, keysOf(ch.Options), want)
	}
	church, _ := c.FindChoice("church")
	sameSet(t, "choice church", keysOf(church.Options), Churches)

	// A person picks only what CreateItem takes; the rules' own categories are marked.
	for _, e := range c.Categories {
		if e.Has(taxsys.FlagRuleOnly) == Category(e.Key).Valid() {
			t.Errorf("category %s: rule_only %v, CreateItem takes it %v", e.Key, e.Has(taxsys.FlagRuleOnly), Category(e.Key).Valid())
		}
		if e.Has(taxsys.FlagPerPerson) != Category(e.Key).PerPerson() || e.Has(taxsys.FlagQualifyingPart) != Category(e.Key).Is35a() {
			t.Errorf("category %s: flags %v", e.Key, e.Flags)
		}
		if e.Parent != string(Category(e.Key).Form()) {
			t.Errorf("category %s: form %s", e.Key, e.Parent)
		}
	}
	// The listed deadline kinds are the overview's; every kind Deadlines returns is declared.
	var listed []string
	for _, e := range c.DeadlineKinds {
		if e.Has(taxsys.FlagListed) {
			listed = append(listed, e.Key)
		}
	}
	if want := []string{"filing", "advisor", "voluntary", "verlustbesch"}; !slices.Equal(listed, want) {
		t.Errorf("listed deadline kinds %v, want %v", listed, want)
	}
	for _, y := range SupportedYears() {
		for _, d := range sys.Deadlines(y, nil, nil) {
			if _, ok := taxsys.FindEntry(c.DeadlineKinds, d.Kind); !ok {
				t.Errorf("%d: deadline kind %s is not declared", y, d.Kind)
			}
		}
	}
	// Every label of the texts is used by the catalogue: none left behind.
	used := map[string]bool{}
	var mark func([]taxsys.Entry)
	mark = func(es []taxsys.Entry) {
		for _, e := range es {
			used[e.LabelKey] = true
			if e.Hint != "" {
				used[e.LabelKey+taxsys.HintSuffix] = true
			}
			mark(e.Children)
		}
	}
	for _, es := range [][]taxsys.Entry{c.Registers, c.Categories, c.Forms, c.LineCategories, c.Depreciations,
		c.InsuranceTypes, c.DeadlineKinds, c.SummaryLines, c.Sections, c.Params} {
		mark(es)
	}
	for _, ch := range c.Choices {
		used[ch.LabelKey] = true
		mark(ch.Options)
	}
	for _, k := range sys.Texts().Keys() {
		if !used[k] {
			t.Errorf("label %s is not used by the catalogue", k)
		}
	}
}

// TestCatalogueParams: the catalogue labels every parameter ListTaxParams shows, in its order, with
// the term the web app showed (German in every language).
func TestCatalogueParams(t *testing.T) {
	for _, y := range SupportedYears() {
		p := mustParams(t, y)
		c, _ := taxsys.CatalogueOf(deSystem{}, y, i18n.RU)
		var want []string
		for _, np := range yearParams(p) {
			want = append(want, np.Key)
		}
		if got := keysOf(c.Params); !slices.Equal(got, want) {
			t.Errorf("%d: params %v, ListTaxParams shows %v", y, got, want)
		}
	}
	c, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.EN)
	if e, _ := taxsys.FindEntry(c.Params, "entfernung_km_21"); e.Label != "Entfernungspauschale ab km 21" || e.Lang != "de" {
		t.Errorf("entfernung_km_21: %q (%s)", e.Label, e.Lang)
	}
}

// TestCatalogueHints: the commute claim's options say what they mean, in the caller's language;
// no other entry has a hint.
func TestCatalogueHints(t *testing.T) {
	ru, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.RU)
	en, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.EN)
	for _, c := range []taxsys.Catalogue{ru, en} {
		for _, ch := range c.Choices {
			for _, o := range ch.Options {
				if (o.Hint != "") != (ch.Key == "commute_mode") {
					t.Errorf("choice %s option %s: hint %q", ch.Key, o.Key, o.Hint)
				}
			}
		}
	}
	auto, _ := en.FindChoice("commute_mode")
	if o, _ := taxsys.FindEntry(auto.Options, "pauschale"); o.Hint !=
		"The Entfernungspauschale only: office days × km. Transit passes are not claimed." {
		t.Errorf("pauschale hint %q", o.Hint)
	}
}

// TestCatalogueLabels: a legal term is German in every language and marked so; a text follows the
// locale. The strings are the ones the web app showed before the catalogue.
func TestCatalogueLabels(t *testing.T) {
	en, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.EN)
	ru, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.RU)
	de, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.DE)
	for _, tc := range []struct {
		list       func(taxsys.Catalogue) []taxsys.Entry
		key        string
		en, ru     string
		lang, deLg string
	}{
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.Categories }, "wk.arbeitsmittel", "Arbeitsmittel", "Arbeitsmittel", "de", ""},
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.Forms }, "N", "Anlage N", "Anlage N", "de", ""},
		// A text has German from the overlay (locales/de.yaml), so it is no fallback in German.
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.LineCategories }, "none", "Not deductible", "Не вычитается", "", ""},
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.InsuranceTypes }, "kv_gkv_voluntary", "GKV voluntary, self-paid",
			"GKV добровольно, сам", "", ""},
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.SummaryLines }, "de:soli", "Solidaritätszuschlag", "Solidaritätszuschlag", "de", ""},
		{func(c taxsys.Catalogue) []taxsys.Entry { return c.Sections }, "purchases", "Purchases", "Покупки", "", ""},
	} {
		e, _ := taxsys.FindEntry(tc.list(en), tc.key)
		r, _ := taxsys.FindEntry(tc.list(ru), tc.key)
		d, _ := taxsys.FindEntry(tc.list(de), tc.key)
		if e.Label != tc.en || r.Label != tc.ru || e.Lang != tc.lang || r.Lang != tc.lang || d.Lang != tc.deLg ||
			(tc.deLg == "en" && d.Label != tc.en) {
			t.Errorf("%s: en %q (%s), ru %q (%s), de %q (%s)", tc.key, e.Label, e.Lang, r.Label, r.Lang, d.Label, d.Lang)
		}
	}
	// A text without the locale falls back to English, and says so.
	if l, lang, _ := (deTexts{}).Label("line_category.none", i18n.Locale("nl")); l != "Not deductible" || lang != "en" {
		t.Errorf("nl: %q (%s)", l, lang)
	}
	// A locale with a country reads its language's texts, which are no fallback.
	if l, lang, _ := (deTexts{}).Label("line_category.none", i18n.Locale("ru-RU")); l != "Не вычитается" || lang != "" {
		t.Errorf("ru-RU: %q (%s)", l, lang)
	}
	line, _ := taxsys.FindEntry(en.SummaryLines, "de:credit_35a")
	if !line.Has(taxsys.FlagCredit) || !line.Has(taxsys.FlagHideZero) {
		t.Errorf("de:credit_35a flags %v", line.Flags)
	}
	sub, _ := taxsys.FindEntry(en.LineCategories, "wk.fortbildung")
	if got := keysOf(sub.Children); !slices.Equal(got, []string{"course", "exam", "literature", "other"}) {
		t.Errorf("wk.fortbildung subcategories %v", got)
	}
}

// TestCatalogueDeclaresLines: every line a German variant carries, a couple's and a single
// person's, is a summary line of the catalogue (ADR 0006 §10).
func TestCatalogueDeclaresLines(t *testing.T) {
	p := mustParams(t, 2025)
	c, _ := taxsys.CatalogueOf(deSystem{}, 2025, i18n.EN)
	for name, in := range map[string]Input{
		"couple": {Persons: []PersonInput{{UserID: ownerID, Gross: dec("81230")}, {UserID: spouseID, Gross: dec("20000")}}},
		"single": {Persons: []PersonInput{{UserID: ownerID, Gross: dec("50000")}}},
	} {
		if err := c.CheckLines(deResult{Compute(p, in)}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
