package cases

import (
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// The steps read the member's locale: German from the pack's de texts, Russian and English as
// before, English for a locale the pack has no texts for.
func TestCaseStepsPerLocale(t *testing.T) {
	opened := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	for locale, want := range map[string][2]string{
		"en":    {"Check the Bescheid; Einspruch deadline", "One month after Bekanntgabe; a letter counts as received on the 4th day after posting. Add the Bescheid to the case: the deadline counts from its date. The Bescheid itself already creates an Einspruch to-do."},
		"de":    {"Den Bescheid prüfen; Einspruchsfrist", "Ein Monat nach der Bekanntgabe; ein Brief gilt am 4. Tag nach der Aufgabe zur Post als bekannt gegeben. Fügen Sie den Bescheid dem Vorgang hinzu: Die Frist zählt ab seinem Datum. Der Bescheid selbst legt bereits eine Aufgabe zum Einspruch an."},
		"de-AT": {"Den Bescheid prüfen; Einspruchsfrist", ""},
		"nl":    {"Check the Bescheid; Einspruch deadline", ""},
	} {
		st := steps(region.Neutral().Rules, KindTax, opened, nil, locale)
		if len(st) != 1 || st[0].Title != want[0] || (want[1] != "" && st[0].Notes != want[1]) {
			t.Errorf("%s: %+v", locale, st)
		}
	}
	if st := steps(region.Neutral().Rules, KindTax, opened, nil, "ru"); st[0].Title != "Проверить Bescheid; срок Einspruch" {
		t.Errorf("ru: %+v", st)
	}
}
