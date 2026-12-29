package taxsys

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// catalogued is fake with a catalogue: one known value per list.
type catalogued struct{ fake }

var _ Cataloguer = catalogued{}

// Validate knows an item category too ("xx:known.cat": the category shape needs a dot).
func (c catalogued) Validate(f Field, v string) error {
	if f == FieldItemCategory && v == "xx:known.cat" {
		return nil
	}
	return c.fake.Validate(f, v)
}

type fakeTexts map[string]string

func (t fakeTexts) Keys() []string { return nil }
func (t fakeTexts) Label(key string, _ i18n.Locale) (string, string, bool) {
	l, ok := t[key]
	return l, "", ok
}

func (catalogued) Texts() TextCatalogue {
	return fakeTexts{"r": "Register", "v": "Value", "l": "Line", "s": "Section", "c": "Choice"}
}

func (c catalogued) Catalogue(year int, _ i18n.Locale) (Catalogue, bool) {
	if _, ok := YearOf(c, year); !ok {
		return Catalogue{}, false
	}
	e := func(key, labelKey string) Entry { return Entry{Key: key, LabelKey: labelKey, Label: "x"} }
	known := e("xx:known", "v")
	cat := e("xx:known.cat", "v")
	cat.Parent = "xx:known"
	return Catalogue{Jurisdiction: "XX", Year: year, Registers: []Entry{e(RegisterTrips, "r")}, Forms: []Entry{known},
		Categories: []Entry{cat}, LineCategories: []Entry{known}, Depreciations: []Entry{known},
		InsuranceTypes: []Entry{known}, DeadlineKinds: []Entry{e("filing", "v")}, SummaryLines: []Entry{e("xx:a", "l")},
		Sections:    []Entry{{Key: "purchases", Parent: "expenses", LabelKey: "s", Label: "x"}},
		Choices:     []Choice{{Key: "mode", Scope: ScopeYear, LabelKey: "c", Label: "x", Options: []Entry{e("a", "v")}, Default: "a"}},
		PersonAttrs: json.RawMessage(`{}`), YearSettings: json.RawMessage(`{"type":"object"}`)}, true
}

func TestCatalogueOf(t *testing.T) {
	if _, ok := CatalogueOf(fake{}, 2025, i18n.EN); ok {
		t.Error("a system without a catalogue has one")
	}
	if _, ok := CatalogueOf(catalogued{}, 2024, i18n.EN); ok {
		t.Error("a catalogue for an unsupported year")
	}
	c, ok := CatalogueOf(catalogued{}, 2025, i18n.EN)
	if !ok {
		t.Fatal("no catalogue")
	}
	if err := c.Check(catalogued{}); err != nil {
		t.Fatal(err)
	}
	if !c.Serves(RegisterTrips) || c.Serves(RegisterPurchases) {
		t.Errorf("Serves: trips %v, purchases %v", c.Serves(RegisterTrips), c.Serves(RegisterPurchases))
	}
	if err := c.CheckRegister(RegisterTrips); err != nil {
		t.Error(err)
	}
	if err := c.CheckRegister(RegisterNotices); !errors.Is(err, ErrNotApplicable) || !strings.Contains(err.Error(), "notices") {
		t.Errorf("CheckRegister(notices) = %v", err)
	}
	if ch, ok := c.FindChoice("mode"); !ok || ch.Default != "a" {
		t.Errorf("FindChoice = %+v, %v", ch, ok)
	}
	if _, ok := c.FindChoice("other"); ok {
		t.Error("FindChoice found a missing choice")
	}
}

// TestCatalogueCheck: each kind of mistake Check reports.
func TestCatalogueCheck(t *testing.T) {
	base := func() Catalogue { c, _ := catalogued{}.Catalogue(2025, i18n.EN); return c }
	for _, tc := range []struct {
		name string
		edit func(*Catalogue)
		want string
	}{
		{"jurisdiction", func(c *Catalogue) { c.Jurisdiction = "YY" }, "jurisdiction"},
		{"year", func(c *Catalogue) { c.Year = 2030 }, "not supported"},
		{"unknown value", func(c *Catalogue) { c.InsuranceTypes[0].Key = "xx:other" }, "insurance types"},
		{"shape", func(c *Catalogue) { c.Categories[0].Key = "Bad Key" }, "categories"},
		{"twice", func(c *Catalogue) { c.Forms = append(c.Forms, c.Forms[0]) }, "twice"},
		{"no label", func(c *Catalogue) { c.Depreciations[0].Label = "" }, "no label"},
		{"label key", func(c *Catalogue) { c.LineCategories[0].LabelKey = "missing" }, "not in the system's texts"},
		{"flag", func(c *Catalogue) { c.DeadlineKinds[0].Flags = []string{"shiny"} }, "unknown flag"},
		{"form", func(c *Catalogue) { c.Categories[0].Parent = "xx:none" }, "is not listed"},
		{"register", func(c *Catalogue) { c.Registers[0].Key = "pets" }, "unknown register"},
		{"line namespace", func(c *Catalogue) { c.SummaryLines[0].Key = "de:est" }, "namespace xx:"},
		{"line shape", func(c *Catalogue) { c.SummaryLines[0].Key = "est" }, "namespace xx:"},
		{"section", func(c *Catalogue) { c.Sections[0].Parent = "" }, "lower snake case"},
		{"scope", func(c *Catalogue) { c.Choices[0].Scope = "unit" }, "scope"},
		{"default", func(c *Catalogue) { c.Choices[0].Default = "b" }, "not an option"},
		{"schema", func(c *Catalogue) { c.YearSettings = json.RawMessage(`[]`) }, "not a JSON object"},
		{"subcategory", func(c *Catalogue) { c.LineCategories[0].Children = []Entry{{Key: "x"}} }, "subcategories of"},
		{"param", func(c *Catalogue) { c.Params = []Entry{{Key: "grundfreibetrag"}} }, "params"},
	} {
		c := base()
		tc.edit(&c)
		err := c.Check(catalogued{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestCatalogueCheckLines(t *testing.T) {
	c, _ := catalogued{}.Catalogue(2025, i18n.EN)
	if err := c.CheckLines(fakeResult{}); err != nil {
		t.Error(err)
	}
	c.SummaryLines = nil
	if err := c.CheckLines(lineResult{}); err == nil || !strings.Contains(err.Error(), `"xx:b"`) {
		t.Errorf("CheckLines = %v", err)
	}
}

type lineResult struct{}

func (lineResult) Variants() []Variant {
	return []Variant{{Key: "xx:a", PerPerson: []PersonOutcome{{Lines: []Line{{Key: "xx:b"}}}}}}
}
func (r lineResult) Chosen(json.RawMessage) Variant { return r.Variants()[0] }
