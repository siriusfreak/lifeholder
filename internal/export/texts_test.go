package export

import (
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The archive's languages come from its document catalogue (ADR 0009 §3); every text picks as it
// did before: ru and en by name, German for anything else.
func TestArchiveLanguages(t *testing.T) {
	if !slices.Equal(Langs, []string{"de", "en", "ru"}) {
		t.Errorf("Langs = %v", Langs)
	}
	for _, l := range Langs {
		if _, ok := readmeTexts[i18n.Locale(l)]; !ok {
			t.Errorf("no README in %s", l)
		}
	}
	for l := range readmeTexts {
		if !slices.Contains(Langs, string(l)) {
			t.Errorf("a README in %s, which is no archive language", l)
		}
	}
	for in, want := range map[string]string{"": "de", "de": "de", "EN": "en", "ru": "ru"} {
		if got, err := ParseLang(in); err != nil || got != want {
			t.Errorf("ParseLang(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"fr", "de-AT", "german"} {
		if _, err := ParseLang(in); err == nil {
			t.Errorf("ParseLang(%q) accepted", in)
		}
	}
	// Whether de is a UI locale is the locale registry's (since I4 the German locale names offer it);
	// the archive's own German texts register nothing there.
}

func TestTextsPickAsBefore(t *testing.T) {
	l := L{RU: "Сумма", EN: "Total", DE: "Betrag"}
	for lang, want := range map[string]string{"ru": "Сумма", "en": "Total", "de": "Betrag", "": "Betrag", "fr": "Betrag"} {
		if got := l.In(lang); got != want {
			t.Errorf("In(%q) = %q, want %q", lang, got, want)
		}
	}
	if got := (L{EN: "x"}).In("de"); got != "" {
		t.Errorf("an empty German label stays empty: %q", got)
	}
	for _, c := range []struct {
		b    bool
		lang string
		want string
	}{
		{true, "ru", "да"}, {false, "ru", "нет"}, {true, "en", "yes"}, {false, "en", "no"},
		{true, "de", "ja"}, {false, "de", "nein"}, {true, "", "ja"}, {false, "fr", "nein"},
	} {
		if got := boolText(c.b, c.lang); got != c.want {
			t.Errorf("boolText(%v, %q) = %q, want %q", c.b, c.lang, got, c.want)
		}
	}
	if readmeTexts.PickChain(langChain("fr")).title != readmeTexts[i18n.DE].title {
		t.Error("README of an unknown language")
	}
}
