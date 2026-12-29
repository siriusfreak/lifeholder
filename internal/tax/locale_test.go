package tax

import "testing"

// English is the default and fallback; a stored ru reads Russian, a German locale German.
func TestParseLocale(t *testing.T) {
	for in, want := range map[string]Locale{"ru": LocaleRU, "en": LocaleEN, "": LocaleEN, "de": LocaleDE, "de-AT": LocaleDE, "nl": LocaleEN} {
		if got := ParseLocale(in); got != want {
			t.Errorf("ParseLocale(%q) = %s, want %s", in, got, want)
		}
	}
}
