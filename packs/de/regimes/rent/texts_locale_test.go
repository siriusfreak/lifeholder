package rent

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// The to-dos and explanations read the member's locale: German for de (the overlay), and the
// English and Russian texts as they were before they became catalogue messages.
func TestTaskTextsPerLocale(t *testing.T) {
	l := berlinLease()
	l.Title = "Musterstraße"
	gross := decimal.RequireFromString("1050")
	s := Step{From: day("2026-03-01"), Gross: &gross}
	old := decimal.RequireFromString("980")
	cases := []struct{ locale, title, notes string }{
		{"en", "Rent went up from 01.03.2026 (Musterstraße): what was it?", "The bank shows €1050.00 instead of €980.00 per month."},
		{"ru", "Аренда выросла с 01.03.2026 (Musterstraße): что это было?", "Банк показывает 1050,00 € вместо 980,00 € в месяц."},
		{"de", "Miete ab 01.03.2026 gestiegen (Musterstraße): Was war das?", "Die Bank zeigt 1050,00 € statt 980,00 € im Monat."},
		{"fr", "Rent went up from 01.03.2026 (Musterstraße): what was it?", "The bank shows €1050.00 instead of €980.00 per month."},
	}
	for _, c := range cases {
		title, notes := Law{}.StepTask(l, s, old, c.locale)
		if title != c.title || !strings.HasPrefix(notes, c.notes) {
			t.Errorf("%s: %q / %q", c.locale, title, notes)
		}
	}
	ex := requestExplanation(LetterReject, RequestCheck{}, "de")
	if !strings.HasPrefix(ex, "Zahlen Sie die bisherige Miete weiter.") || !strings.HasSuffix(ex, "persönlich mit Zeugen).") {
		t.Errorf("de explanation: %q", ex)
	}
}
