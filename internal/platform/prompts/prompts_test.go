package prompts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var testBase = Base{
	Task: "test.letter",
	Text: map[string]string{"en": "Read the letter of {{who}}{{place}}.{{terms}}", "ru": "Прочти письмо {{who}}{{place}}.{{terms}}"},
	Slots: map[string]map[string]string{
		"who":   {"en": "a household", "ru": "семьи"},
		"terms": {"en": ""},
	},
	Vars: []string{"place"},
}

func book(t *testing.T, files map[string]string) *Book {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	b, err := LoadBook("zz", fsys)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const letterFragments = `catalog: prompts
schema: 1
version: 2026-12-26
task: test.letter
entries:
  - key: who
    text: {en: "a Zedish household", ru: "зедской семьи"}
  - key: terms
    text: {en: " Zedish terms stay Zedish.", ru: " Зедские термины не переводи."}
  - key: enum.category
    values: [alpha, beta, none]
`

func TestRender(t *testing.T) {
	if err := testBase.Check(); err != nil {
		t.Fatal(err)
	}
	zz := book(t, map[string]string{"prompts/test.letter.yaml": letterFragments})
	if err := CheckBook(zz, testBase); err != nil {
		t.Fatal(err)
	}
	neutral := NewHousehold("NL", []string{"nl", "en"}, nil)
	packed := NewHousehold("DE", nil, zz)
	for _, tc := range []struct {
		h    Household
		loc  i18n.Locale
		want string
	}{
		{neutral, "en", "Read the letter of a household in the Netherlands."},
		{neutral, "ru", "Прочти письмо семьи в Нидерландах."},
		{packed, "en", "Read the letter of a Zedish household in Germany. Zedish terms stay Zedish."},
		{packed, "ru", "Прочти письмо зедской семьи в Германии. Зедские термины не переводи."},
		// A locale without a base text reads the English base and the English fragments.
		{packed, "de", "Read the letter of a Zedish household in Germany. Zedish terms stay Zedish."},
		{packed, "ru-RU", "Прочти письмо зедской семьи в Германии. Зедские термины не переводи."},
	} {
		r := testBase.Render(tc.h, tc.loc, map[string]string{"place": tc.h.Place(string(tc.loc))})
		if r.Text != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.h.Pack(), tc.loc, r.Text, tc.want)
		}
	}
	// The version is the base's hash per locale, plus the pack's fragment hash.
	a, b := testBase.Render(neutral, "en", nil), testBase.Render(packed, "en", nil)
	if len(a.Version) != 8 || !strings.HasPrefix(b.Version, a.Version+"+zz.") || len(b.Version) != 8+4+8 {
		t.Errorf("versions %q, %q", a.Version, b.Version)
	}
	if ru := testBase.Render(neutral, "ru", nil); ru.Version == a.Version || ru.Locale != "ru" {
		t.Errorf("ru version %q locale %q", ru.Version, ru.Locale)
	}
	other := book(t, map[string]string{"prompts/test.letter.yaml": strings.Replace(letterFragments, "Zedish household", "Zedish home", 1)})
	if c := testBase.Render(NewHousehold("DE", nil, other), "en", nil); c.Version == b.Version {
		t.Error("another fragment kept the version")
	}
	if got := llm.PromptVersionFrom(b.Context(context.Background())); got != b.Version {
		t.Errorf("context carries %q", got)
	}
	// Enums: the pack's values, else the neutral list.
	if got := packed.Enum("test.letter", "category", []string{"none"}); !slices.Equal(got, []string{"alpha", "beta", "none"}) {
		t.Errorf("pack enum %v", got)
	}
	if got := neutral.Enum("test.letter", "category", []string{"none"}); !slices.Equal(got, []string{"none"}) {
		t.Errorf("neutral enum %v", got)
	}
}

func TestBaseAndBookChecks(t *testing.T) {
	for name, b := range map[string]Base{
		"no en":            {Task: "t.x", Text: map[string]string{"ru": "x"}},
		"unknown":          {Task: "t.x", Text: map[string]string{"en": "{{who}}"}},
		"slot and var":     {Task: "t.x", Text: map[string]string{"en": "{{a}}"}, Slots: map[string]map[string]string{"a": {}}, Vars: []string{"a"}},
		"malformed task":   {Task: "T x", Text: map[string]string{"en": "x"}},
		"bad locale field": {Task: "t.x", Text: map[string]string{"en": "x", "RU": "y"}},
	} {
		if err := b.Check(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A pack's slot the base does not declare, and a fragment missing a base locale.
	wrong := book(t, map[string]string{"prompts/test.letter.yaml": `catalog: prompts
schema: 1
version: 2026-12-26
task: test.letter
entries:
  - key: whom
    text: {en: x, ru: y}
  - key: who
    text: {en: x}
`})
	err := CheckBook(wrong, testBase)
	if err == nil || !strings.Contains(err.Error(), `slot "whom"`) || !strings.Contains(err.Error(), `slot "who" has no ru text`) {
		t.Errorf("CheckBook = %v", err)
	}
	Register(Base{Task: "test.registered", Text: map[string]string{"en": "x"}})
	defer func() {
		if recover() == nil {
			t.Error("a second registration did not panic")
		}
	}()
	Register(Base{Task: "test.registered", Text: map[string]string{"en": "y"}})
}

func TestCatalogueKinds(t *testing.T) {
	head := "catalog: prompts\nschema: 1\nversion: 2026-12-26\ntask: test.x\nentries:\n"
	for name, body := range map[string]string{
		"an enum with a text":    "  - key: enum.a\n    text: {en: x}\n",
		"a slot with values":     "  - key: a\n    values: [x]\n",
		"a slot without en":      "  - key: a\n    text: {ru: x}\n",
		"a non-canonical locale": "  - key: a\n    text: {en: x, ru_RU: y}\n",
		"a repeated enum value":  "  - key: enum.a\n    values: [x, x]\n",
		"a malformed enum value": "  - key: enum.a\n    values: ['x y']\n",
		"a repeated key":         "  - key: a\n    text: {en: x}\n  - key: a\n    text: {en: y}\n",
		"an empty enum":          "  - key: enum.a\n    values: []\n",
		"an unknown entry field": "  - key: a\n    text: {en: x}\n    note: y\n",
	} {
		if _, err := FragmentsKind.Parse("x.yaml", []byte(head+body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := FragmentsKind.Parse("x.yaml", []byte(strings.Replace(head, "task: test.x", "task: Test X", 1)+"  - key: a\n    text: {en: x}\n")); err == nil {
		t.Error("a malformed task: accepted")
	}
	ghead := "catalog: glossary\nschema: 1\nversion: 2026-12-26\nlanguage: de\nentries:\n"
	good := "  - key: a\n    term: Anlage N\n    explain: {en: x, ru: y}\n"
	if _, err := GlossaryKind.Parse("g.yaml", []byte(ghead+good)); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"a term twice":   good + "  - key: b\n    term: anlage n\n    explain: {en: x}\n",
		"no term":        "  - key: a\n    explain: {en: x}\n",
		"a padded term":  "  - key: a\n    term: ' x'\n    explain: {en: x}\n",
		"no explanation": "  - key: a\n    term: x\n    explain: {ru: x}\n",
	} {
		if _, err := GlossaryKind.Parse("g.yaml", []byte(ghead+body)); err == nil {
			t.Errorf("glossary %s: accepted", name)
		}
	}
	if _, err := GlossaryKind.Parse("g.yaml", []byte(strings.Replace(ghead, "language: de", "language: de-DE", 1)+good)); err == nil {
		t.Error("glossary of a locale, not a language: accepted")
	}
	// Both kinds are declared for the packs' data folders.
	for _, id := range []string{"prompts", "glossary"} {
		if _, ok := catalog.Kinds.Lookup(id); !ok {
			t.Errorf("kind %s not declared", id)
		}
	}
}

// Check's book check at the start: a pack's fragments of a registered base are checked against it
// (CheckBook), the fragments of a task no linked module registers are left alone, and the glossary
// is in the pack's legal-terms language.
func TestCheckAgainstRegisteredBases(t *testing.T) {
	checked := testBase
	checked.Task = "test.checked"
	Register(checked)
	good := strings.Replace(letterFragments, "task: test.letter", "task: test.checked", 1)
	if err := checkBook(book(t, map[string]string{"prompts/test.checked.yaml": good}), "de"); err != nil {
		t.Errorf("a book that fits its base: %v", err)
	}
	bad := book(t, map[string]string{
		"prompts/test.checked.yaml":  strings.Replace(good, "key: who\n", "key: whom\n", 1),
		"prompts/test.unlinked.yaml": strings.Replace(letterFragments, "task: test.letter", "task: test.unlinked", 1),
	})
	err := checkBook(bad, "de")
	if err == nil || !strings.Contains(err.Error(), `task test.checked: slot "whom"`) || strings.Contains(err.Error(), "test.unlinked") {
		t.Errorf("checkBook = %v", err)
	}
	// The glossary is in the pack's legal-terms language.
	g := "catalog: glossary\nschema: 1\nversion: 2026-12-26\nlanguage: de\nentries: []\n"
	withGlossary := book(t, map[string]string{"prompts/test.checked.yaml": good, "glossary.yaml": g})
	if err := checkBook(withGlossary, "de"); err != nil {
		t.Errorf("a German glossary of a German pack: %v", err)
	}
	if err := checkBook(withGlossary, "nl"); err == nil || !strings.Contains(err.Error(), `the glossary is in "de"`) {
		t.Errorf("a German glossary of a Dutch pack: %v", err)
	}
}

func TestCompileRefusesDuplicates(t *testing.T) {
	reg := catalog.NewRegistry()
	reg.Declare(FragmentsKind)
	reg.Declare(GlossaryKind)
	g := "catalog: glossary\nschema: 1\nversion: 2026-12-26\nlanguage: de\nentries: []\n"
	set, err := reg.Load(fstest.MapFS{
		"a.yaml": {Data: []byte(letterFragments)}, "b.yaml": {Data: []byte(letterFragments)},
		"g1.yaml": {Data: []byte(g)}, "g2.yaml": {Data: []byte(g)},
	}, "data/")
	if err != nil {
		t.Fatal(err)
	}
	_, err = Compile("zz", set)
	if err == nil || !strings.Contains(err.Error(), "a second file of task test.letter") || !strings.Contains(err.Error(), "2 glossaries") {
		t.Errorf("Compile = %v", err)
	}
}

// The German pack's data folder holds a book: fragments of the core's tasks, the glossary in the
// pack's legal language.
func TestGermanBookLoads(t *testing.T) {
	de, err := LoadBook("de", os.DirFS(filepath.Join("..", "..", "..", "packs", "de", "data")))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(de.Tasks(), "agent.system") {
		t.Errorf("tasks %v", de.Tasks())
	}
	terms, lang := de.Glossary()
	if lang != "de" || len(terms) < 10 {
		t.Errorf("glossary %q, %d terms", lang, len(terms))
	}
}

func TestResolver(t *testing.T) {
	t.Cleanup(func() { Use(nil) })
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := context.Background()
	if h, ok := Resolve(ctx, me); ok || h.Pack() != "" || !slices.Equal(h.Languages, []string{"de", "en", "ru"}) {
		t.Errorf("no resolver: %+v %v", h, ok)
	}
	if _, ok := Locality(ctx, me); ok {
		t.Error("no resolver: the locality is known")
	}
	fail := false
	Use(NewResolver(nil, func(_ context.Context, sc scope.Scope) (string, []string, error) {
		if sc != me {
			t.Errorf("settings of %v", sc)
		}
		if fail {
			return "", nil, errors.New("db down")
		}
		return "NL", []string{"nl-NL", "en"}, nil
	}, nil))
	h, ok := Resolve(ctx, me)
	if !ok || h.Country != "NL" || !slices.Equal(h.Languages, []string{"nl", "en"}) || h.Pack() != "" {
		t.Errorf("resolved %+v %v", h, ok)
	}
	// Without an enabled pack the layer still gets the country's pack id: that pack's recognisers mask
	// when the binary has them (llm.RecognizersFor leaves out a pack that registered none).
	if loc, ok := Locality(ctx, me); !ok || loc.Pack != "nl" || !slices.Equal(loc.Languages, []string{"nl", "en"}) {
		t.Errorf("locality %+v %v", loc, ok)
	}
	if got := FromContext(scope.With(ctx, me)); got.Country != "NL" {
		t.Errorf("from the context: %+v", got)
	}
	if got := FromContext(ctx); got.Country != "" {
		t.Errorf("without a scope: %+v", got)
	}
	fail = true
	if h, ok := Resolve(ctx, me); ok || h.Country != "" || len(h.Languages) != 3 {
		t.Errorf("settings unreadable: %+v %v", h, ok)
	}
	if _, ok := Locality(ctx, me); ok {
		t.Error("settings unreadable: the locality is known")
	}
}

// A household's book is its enabled pack's, compiled once.
func TestResolverReadsThePack(t *testing.T) {
	reg := catalog.NewRegistry()
	reg.Declare(FragmentsKind)
	set, err := reg.Load(fstest.MapFS{"prompts/test.letter.yaml": {Data: []byte(letterFragments)}}, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile("zz", set)
	if err != nil {
		t.Fatal(err)
	}
	r := ResolverFunc(func(context.Context, scope.Scope) (Household, bool) { return NewHousehold("ZZ", nil, b), true })
	h, _ := r.Household(context.Background(), scope.Scope{})
	if h.Pack() != "zz" || Of(nil) != nil {
		t.Errorf("pack %q", h.Pack())
	}
	// Of on an enabled pack without fragments: an empty book, the pack's id.
	if got := Of(&pack.Enabled{}); got == nil || len(got.Tasks()) != 0 {
		t.Errorf("Of(empty) = %+v", got)
	}
}

func TestPlaces(t *testing.T) {
	for _, tc := range []struct{ country, loc, want string }{
		{"DE", "en", "in Germany"}, {"NL", "en", "in the Netherlands"}, {"DE", "ru", "в Германии"}, {"BR", "ru", "в стране BR"},
		{"DE", "de", "in Germany"}, {"", "en", ""}, {"ZZ", "en", ""}, {"ZZ", "ru", ""}, {"FR", "ru-RU", "во Франции"},
	} {
		if got := In(tc.country, tc.loc); got != tc.want {
			t.Errorf("In(%s, %s) = %q, want %q", tc.country, tc.loc, got, tc.want)
		}
	}
	if got := NewHousehold("", nil, nil).Place("en"); got != "" {
		t.Errorf("no country: %q", got)
	}
	for code, want := range map[string]string{"de": "German", "ru": "Russian", "en": "English", "nl": "Dutch", "xx": "xx"} {
		if got := LanguageEN(code); got != want {
			t.Errorf("LanguageEN(%s) = %q", code, got)
		}
	}
}
