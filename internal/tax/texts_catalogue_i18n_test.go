package tax

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The tax overlay is held to the rules of the keyed catalogues' archtest (i18n_overlays_test.go):
// every overlay text keeps the English text's {name} placeholders, its fmt verbs in order (texts
// formatted with fmt) and its
// joining spaces, and German covers at least 95 % of the catalogue (ADR 0009 §6).
func TestTaxCatalogueOverlay(t *testing.T) {
	localized()
	brace := regexp.MustCompile(`\{[A-Za-z_][A-Za-z0-9_]*\}`)
	verb := regexp.MustCompile(`%[-+# 0]*\d*(\.\d+)?[a-zA-Z%]`)
	sorted := func(s string) []string { p := brace.FindAllString(s, -1); slices.Sort(p); return p }
	keys := taxCatalogue.Keys()
	de := 0
	for _, k := range keys {
		m := taxCatalogue.Message(k)
		en, ok := m[i18n.DE]
		if !ok {
			continue
		}
		de++
		ref := m[i18n.EN]
		if !slices.Equal(sorted(ref), sorted(en)) {
			t.Errorf("%s: placeholders %v, English %v", k, sorted(en), sorted(ref))
		}
		// Only localTexts are formatted with fmt (say); the others fill {name} placeholders, and
		// "45 % of" is no verb there.
		if strings.HasPrefix(k, "text.") && !slices.Equal(verb.FindAllString(ref, -1), verb.FindAllString(en, -1)) {
			t.Errorf("%s: fmt verbs differ from English", k)
		}
		if strings.HasPrefix(ref, " ") != strings.HasPrefix(en, " ") || strings.HasSuffix(ref, " ") != strings.HasSuffix(en, " ") {
			t.Errorf("%s: the English text's leading or trailing space joins it with another text", k)
		}
	}
	if share := float64(de) / float64(len(keys)); share < 0.95 {
		t.Errorf("de covers %d of %d tax texts (%.0f %%, at least 95 %% needed)", de, len(keys), 100*share)
	}
	t.Logf("tax catalogue: de %d of %d, ru %.3f", de, len(keys), taxCatalogue.Coverage(i18n.RU))
}

// A German member reads a finding, a catalogue label, a to-do and money in German; English and
// Russian are what they were.
func TestTaxTextsInGerman(t *testing.T) {
	f := Finding{RuleID: "R001", Variant: "obliged", Params: map[string]string{"classes": "III/V", "deadline": "2026-07-31"}}
	title, detail := RenderFinding(f, LocaleDE)
	if title != "Erklärung Pflicht: fällig am 31.07.2026" || !strings.HasPrefix(detail, "Die Steuerklassen III/V machen") {
		t.Errorf("de: %q / %q", title, detail)
	}
	if title, _ := RenderFinding(f, LocaleEN); title != "Filing required — due 31 Jul 2026" {
		t.Errorf("en: %q", title)
	}
	if title, _ := RenderFinding(f, LocaleRU); title != "Декларация обязательна — срок 31.07.2026" {
		t.Errorf("ru: %q", title)
	}
	if label, lang, _ := (deTexts{}).Label("line_category.none", i18n.DE); label != "Nicht absetzbar" || lang != "" {
		t.Errorf("label de: %q (%q)", label, lang)
	}
	if got := ParseLocale("de"); got != LocaleDE {
		t.Errorf("ParseLocale(de) = %q", got)
	}
	if got := ParseLocale("nl"); got != LocaleEN {
		t.Errorf("ParseLocale(nl) = %q", got)
	}
	title, _ = elsterTaskText(LocaleDE, 2025, "05.03.2026", "07.04.2026")
	if title != "ELSTER: den Steuerbescheid 2025 herunterladen und unter Dokumente ablegen" {
		t.Errorf("elster de: %q", title)
	}
	if title, _ = elsterTaskText(LocaleEN, 2025, "05.03.2026", "07.04.2026"); title != "ELSTER: download the Steuerbescheid 2025 and add it to Documents" {
		t.Errorf("elster en: %q", title)
	}
}
