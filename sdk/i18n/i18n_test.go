package i18n

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/shopspring/decimal"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Locale{
		"en": "en", "ru": "ru", " de ": "de", "EN": "en", "nl-be": "nl-BE", "nl-BE": "nl-BE", "pt-BR": "pt-BR",
		"fil": "fil", "iw": "he",
	} {
		if got, err := Parse(in); err != nil || got != want {
			t.Errorf("Parse(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "e", "english", "en_GB", "en-", "en-GBR", "en-419", "zz", "en-ZZ", "und", "de-DE-x", "ru RU"} {
		if got, err := Parse(in); err == nil || !errors.Is(err, ErrLocale) {
			t.Errorf("Parse(%q) = %q, %v; want ErrLocale", in, got, err)
		}
	}
	if l, err := ParseLanguage("de"); err != nil || l != DE {
		t.Errorf("ParseLanguage(de) = %q, %v", l, err)
	}
	if _, err := ParseLanguage("de-AT"); err == nil {
		t.Error("ParseLanguage accepts a region")
	}
	if !Locale("nl-BE").Valid() || Locale("nl_BE").Valid() || Locale("").Valid() {
		t.Error("Valid")
	}
	if Locale("nl-BE").Language() != "nl" || EN.Language() != EN {
		t.Error("Language")
	}
}

func TestChain(t *testing.T) {
	for _, c := range []struct {
		in   []Locale
		want []Locale
	}{
		{nil, []Locale{EN}},
		{[]Locale{RU}, []Locale{RU, EN}},
		{[]Locale{"nl-BE", RU}, []Locale{"nl-BE", "nl", RU, EN}},
		{[]Locale{"", EN, RU}, []Locale{EN, RU}},
		{[]Locale{"de-AT", DE}, []Locale{"de-AT", DE, EN}},
	} {
		if got := Chain(c.in...); !slices.Equal(got, c.want) {
			t.Errorf("Chain(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

// pick is the helper every module had before the codemod: ru for "ru", en for anything else.
func pick(locale, ru, en string) string {
	if locale != "ru" {
		return en
	}
	return ru
}

// TestTextPicksAsTheOldHelpers: a {ru, en} Text answers what pick(locale, ru, en) answered for
// every locale a user row or a module can hold (the stored locales are canonical, without a
// region), so the codemod changes no output.
func TestTextPicksAsTheOldHelpers(t *testing.T) {
	txt := Text{RU: "Срок", EN: "Deadline"}
	for _, loc := range []string{"ru", "en", "", "de", "nl", "uk", "RU", "xx", "simple"} {
		if got, want := txt.Pick(Locale(loc)), pick(loc, "Срок", "Deadline"); got != want {
			t.Errorf("Pick(%q) = %q, pick = %q", loc, got, want)
		}
	}
	// An empty entry answers: the helper returned the empty argument too.
	if got := (Text{RU: "", EN: "x"}).Pick(RU); got != "" {
		t.Errorf("empty ru = %q", got)
	}
	// The chain's other steps: a region falls back to its language, a third locale is used once
	// it exists, a text without en answers "".
	if got := txt.Pick("ru-RU"); got != "Срок" {
		t.Errorf("ru-RU = %q", got)
	}
	if got := (Text{RU: "a", EN: "b", DE: "c"}).Pick("de-AT"); got != "c" {
		t.Errorf("de-AT = %q", got)
	}
	if got := (Text{RU: "a"}).Pick(DE); got != "" {
		t.Errorf("no en = %q", got)
	}
	if got := txt.PickChain(Chain(DE, RU)); got != "Срок" {
		t.Errorf("chain de, ru = %q", got)
	}
	type pair struct{ Title, Detail string }
	v := Variants[pair]{RU: {"Т", "Д"}, EN: {"T", "D"}}
	if v.Pick(RU).Title != "Т" || v.Pick(DE).Detail != "D" || (Variants[pair]{}).Pick(EN) != (pair{}) {
		t.Error("Variants.Pick")
	}
}

func TestCatalogue(t *testing.T) {
	r := NewRegistry(Config{})
	c, err := r.Register("demo", Interface, Messages{
		"greeting":    {EN: "Hello, {name}!", RU: "Привет, {name}!"},
		"days#one":    {EN: "{n} day", RU: "{n} день"},
		"days#few":    {RU: "{n} дня", EN: "{n} days (few)"},
		"days#many":   {RU: "{n} дней"},
		"days#other":  {EN: "{n} days", RU: "{n} дня (other)"},
		"only.en":     {EN: "English only"},
		"due.on_date": {EN: "Due {date}", RU: "Срок {date}"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ru, en := c.For(RU), c.For(EN)
	if got := ru.T("greeting", map[string]any{"name": "Аня"}); got != "Привет, Аня!" {
		t.Errorf("ru greeting = %q", got)
	}
	if got := c.For(DE).T("greeting", map[string]any{"name": "Anna"}); got != "Hello, Anna!" {
		t.Errorf("de falls back to en: %q", got)
	}
	if got := ru.T("only.en", nil); got != "English only" {
		t.Errorf("ru missing = %q", got)
	}
	if got := ru.T("greeting", nil); got != "Привет, {name}!" {
		t.Errorf("a missing argument stays visible: %q", got)
	}
	if got := en.T("no.such.key", nil); got != "no.such.key" {
		t.Errorf("unknown key = %q", got)
	}
	for n, want := range map[int]string{1: "1 день", 21: "21 день", 3: "3 дня", 24: "24 дня", 5: "5 дней", 11: "11 дней",
		0: "0 дней", 112: "112 дней", -2: "-2 дня"} {
		if got := ru.Plural("days", n, nil); got != want {
			t.Errorf("ru Plural(%d) = %q, want %q", n, got, want)
		}
	}
	for n, want := range map[int]string{1: "1 day", 2: "2 days", 0: "0 days"} {
		if got := en.Plural("days", n, nil); got != want {
			t.Errorf("en Plural(%d) = %q, want %q", n, got, want)
		}
	}
	if got := c.For(DE).Plural("days", 1, nil); got != "1 day" {
		t.Errorf("de plural falls back to en's form of n: %q", got)
	}
	if got := en.Plural("days", 2, map[string]any{"n": "two"}); got != "two days" {
		t.Errorf("args n wins: %q", got)
	}
	if ru.Locale() != RU || en.Money(decimal.RequireFromString("1.5"), "EUR") != "€1.50" {
		t.Error("Locale/Money")
	}
	if got := ru.Date(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), DateLong); got != "15 декабря 2026" {
		t.Errorf("ru long date = %q", got)
	}
	// Coverage: 4 messages (the plural group once); ru lacks only.en.
	if got := c.Coverage(RU); got != 0.75 {
		t.Errorf("ru coverage = %v", got)
	}
	if got := c.Missing(RU); !slices.Equal(got, []string{"only.en"}) {
		t.Errorf("ru missing = %v", got)
	}
	if !slices.Equal(c.Keys(), []string{"days", "due.on_date", "greeting", "only.en"}) {
		t.Errorf("keys = %v", c.Keys())
	}
	// FromContext follows the caller's chain.
	ctx := WithLocale(context.Background(), "de", RU)
	if got := c.FromContext(ctx).T("greeting", map[string]any{"name": "x"}); got != "Привет, x!" {
		t.Errorf("context chain de → ru: %q", got)
	}
	if LocaleFrom(context.Background()) != EN || LocaleFrom(ctx) != DE {
		t.Error("LocaleFrom")
	}
}

func TestRegisterRefusesBrokenCatalogues(t *testing.T) {
	for name, m := range map[string]Messages{
		"no en":            {"a": {RU: "а"}},
		"bad key":          {"Bad Key": {EN: "x"}},
		"bad plural form":  {"a#several": {EN: "x"}},
		"plural no other":  {"a#one": {EN: "x"}},
		"plural and plain": {"a": {EN: "x"}, "a#other": {EN: "y"}},
		"bad locale":       {"a": {EN: "x", "ru_RU": "y"}},
		"non-canonical":    {"a": {EN: "x", "RU": "y"}},
	} {
		if _, err := NewRegistry(Config{}).Register("demo", Interface, m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	r := NewRegistry(Config{})
	if _, err := r.Register("demo", Interface, Messages{"a": {EN: "x"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Register("demo", Interface, Messages{"a": {EN: "x"}}); err == nil {
		t.Error("a unit registered twice")
	}
	if _, err := r.Register("Bad Unit", Interface, Messages{}); err == nil {
		t.Error("bad unit name accepted")
	}
}

func TestOverlays(t *testing.T) {
	r := NewRegistry(Config{})
	c, err := r.Register("demo", Document, Messages{
		"page.for":   {EN: "For", RU: "Для"},
		"page.valid": {EN: "Valid until", RU: "Действует до"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"locales/nl.yaml":   {Data: []byte("page.for: Voor\npage.valid: Geldig tot\n")},
		"locales/fr.yaml":   {Data: []byte("page.for: Pour\n")},
		"locales/README.md": {Data: []byte("not an overlay")},
	}
	if err := c.LoadOverlays(fsys, "locales"); err != nil {
		t.Fatal(err)
	}
	if got := c.For("nl").T("page.valid", nil); got != "Geldig tot" {
		t.Errorf("nl overlay = %q", got)
	}
	// fr covers half: below the 80 % a document language needs; nl is complete.
	if got := c.Languages(); !slices.Equal(got, []Locale{EN, "nl", RU}) {
		t.Errorf("languages = %v", got)
	}
	if !c.Has("nl") || c.Has("fr") {
		t.Error("Has")
	}
	for name, fsys := range map[string]fstest.MapFS{
		"unknown key": {"l/de.yaml": {Data: []byte("page.nope: x\n")}},
		"bad name":    {"l/german.yaml": {Data: []byte("page.for: Für\n")}},
		"en overlay":  {"l/en.yaml": {Data: []byte("page.for: For\n")}},
		"not a map":   {"l/de.yaml": {Data: []byte("- a\n- b\n")}},
	} {
		if err := c.LoadOverlays(fsys, "l"); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRegistryLocales(t *testing.T) {
	r := NewRegistry(Config{})
	if _, err := r.Register("core", Interface, Messages{
		"a": {EN: "a", RU: "а", DE: "a"}, "b": {EN: "b", RU: "б", DE: "b"},
		"c": {EN: "c", RU: "в", DE: "c"}, "d": {EN: "d", RU: "г", DE: "d"},
		"e": {EN: "e", RU: "д", "nl": "e"},
	}); err != nil {
		t.Fatal(err)
	}
	// A document catalogue in fr makes fr no UI locale.
	if _, err := r.Register("page", Document, Messages{"x": {EN: "x", "fr": "x"}}); err != nil {
		t.Fatal(err)
	}
	if got := r.Locales(); !slices.Equal(got, []Locale{EN, DE, RU}) {
		t.Errorf("locales = %v (de 80 %%, nl 20 %%)", got)
	}
	if r.Coverage(DE) != 0.8 || r.Coverage("fr") != 0 {
		t.Errorf("coverage de %v fr %v", r.Coverage(DE), r.Coverage("fr"))
	}
	if err := r.Configure(Config{MinCoverage: 0.9}); err != nil {
		t.Fatal(err)
	}
	if got := r.Locales(); !slices.Equal(got, []Locale{EN, RU}) {
		t.Errorf("90 %%: %v", got)
	}
	if err := r.Configure(Config{Locales: []Locale{RU}}); err != nil {
		t.Fatal(err)
	}
	if got := r.Locales(); !slices.Equal(got, []Locale{EN, RU}) {
		t.Errorf("narrowed to ru: %v", got)
	}
	if err := r.Configure(Config{Locales: []Locale{"fr"}}); err == nil || !strings.Contains(err.Error(), "LIFEHOLDER_LOCALES") {
		t.Errorf("a locale without interface texts: %v", err)
	}
	if err := r.Configure(Config{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		in   []Locale
		want Locale
	}{
		{[]Locale{RU}, RU}, {[]Locale{"de-AT"}, DE}, {[]Locale{"nl", RU}, RU}, {[]Locale{"fr"}, EN}, {nil, EN},
	} {
		if got := r.Resolve(c.in...); got != c.want {
			t.Errorf("Resolve(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	if !r.Supports(RU) || r.Supports("nl") || !r.Supports(EN) {
		t.Error("Supports")
	}
}

// TestDefaultRegistry: the build offers en, ru (the owner's household speaks ru) and de: the locale
// names are complete in all three (the units' German texts are overlays each catalogue loads when it
// registers).
func TestDefaultRegistry(t *testing.T) {
	if got := Default().Locales(); !slices.Equal(got, []Locale{EN, DE, RU}) {
		t.Errorf("default locales = %v", got)
	}
	if Name(RU, RU) != "Русский" || Name(EN, RU) != "Английский" || Name("xx", EN) != "xx" {
		t.Error("Name")
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := LoadConfig(env(map[string]string{"LIFEHOLDER_LOCALES": "ru, en,ru", "LIFEHOLDER_LOCALE_COVERAGE": "95%"}))
	if err != nil || !slices.Equal(c.Locales, []Locale{RU, EN}) || c.MinCoverage != 0.95 {
		t.Errorf("config %+v %v", c, err)
	}
	if c, err := LoadConfig(env(nil)); err != nil || len(c.Locales) != 0 || c.MinCoverage != 0 {
		t.Errorf("empty %+v %v", c, err)
	}
	for _, m := range []map[string]string{
		{"LIFEHOLDER_LOCALES": "russian"}, {"LIFEHOLDER_LOCALE_COVERAGE": "0"}, {"LIFEHOLDER_LOCALE_COVERAGE": "120"},
		{"LIFEHOLDER_LOCALE_COVERAGE": "most"},
	} {
		if _, err := LoadConfig(env(m)); err == nil {
			t.Errorf("%v accepted", m)
		}
	}
}

// TestMoneyAsTax: Money writes euros as tax.FormatEUR does in ru and en.
func TestMoneyAsTax(t *testing.T) {
	for _, c := range []struct {
		amount string
		loc    Locale
		want   string
	}{
		{"1234567.5", RU, "1\u00a0234\u00a0567,50\u00a0€"},
		{"-82", EN, "−€82.00"},
		{"0", EN, "€0.00"},
		{"999.999", RU, "1\u00a0000,00\u00a0€"},
		{"-0.001", RU, "−0,00\u00a0€"},
		{"1234.5", DE, "1.234,50\u00a0€"},
		{"1234.5", "nl", "€\u00a01.234,50"},
		{"1234.5", "nl-BE", "€\u00a01.234,50"},
		{"1234.5", "xx", "€1,234.50"},
	} {
		if got := Money(decimal.RequireFromString(c.amount), "EUR", c.loc); got != c.want {
			t.Errorf("Money(%s, %s) = %q, want %q", c.amount, c.loc, got, c.want)
		}
	}
	if got := Money(decimal.RequireFromString("1234"), "JPY", EN); got != "¥1,234" {
		t.Errorf("JPY = %q", got)
	}
	if got := Money(decimal.RequireFromString("12"), "CHF", EN); got != "CHF\u00a012.00" {
		t.Errorf("CHF = %q", got)
	}
	if got := Money(decimal.RequireFromString("12"), "SEK", RU); got != "12,00\u00a0SEK" {
		t.Errorf("SEK = %q", got)
	}
	if got := Number(decimal.RequireFromString("-1234.5"), 1, RU); got != "−1\u00a0234,5" {
		t.Errorf("Number = %q", got)
	}
}

// TestDateAsBefore: DateDefault is tax.FormatDate, DateWeekday notify's fmtDay.
func TestDateAsBefore(t *testing.T) {
	d := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		loc   Locale
		style Style
		want  string
	}{
		{RU, DateDefault, "15.12.2026"}, {EN, DateDefault, "15 Dec 2026"}, {DE, DateDefault, "15.12.2026"},
		{EN, DateWeekday, "Tue 15 Dec 2026"}, {RU, DateWeekday, "15.12.2026"},
		{EN, DateNumeric, "15/12/2026"}, {"nl", DateNumeric, "15-12-2026"},
		{EN, DateLong, "15 December 2026"}, {DE, DateLong, "15. Dezember 2026"}, {"nl", DateLong, "15 december 2026"},
		{"xx", DateDefault, "15 Dec 2026"}, {EN, Style(42), "15 Dec 2026"},
	} {
		if got := Date(d, c.style, c.loc); got != c.want {
			t.Errorf("Date(%s, %d) = %q, want %q", c.loc, c.style, got, c.want)
		}
	}
	if got := Date(time.Date(2026, 3, 5, 0, 0, 0, 0, time.UTC), DateLong, RU); got != "5 марта 2026" {
		t.Errorf("ru March = %q", got)
	}
}
