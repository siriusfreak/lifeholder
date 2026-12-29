package utilities

import (
	"testing"
	"time"
)

// A German member's to-dos are German (the overlay), not the English fallback; en and ru stay.
func TestTaskTextsPerLocale(t *testing.T) {
	until := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	c := Contract{Provider: "Beispielstrom", GuaranteeUntil: &until}
	for locale, want := range map[string]string{
		"en": "Preisgarantie of Beispielstrom ends 30.06.2026: compare tariffs",
		"ru": "Preisgarantie Beispielstrom заканчивается 30.06.2026: сравнить тарифы",
		"de": "Preisgarantie von Beispielstrom endet am 30.06.2026: Tarife vergleichen",
	} {
		if got, _ := guaranteeText(locale, c); got != want {
			t.Errorf("%s: %q, want %q", locale, got, want)
		}
	}
	if title, _ := readingsText("de"); title != "Zähler ablesen" {
		t.Errorf("de readings: %q", title)
	}
}
