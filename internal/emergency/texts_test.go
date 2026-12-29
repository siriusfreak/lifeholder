package emergency

import (
	"strings"
	"testing"
	"time"
)

// TestToDoTexts: the switch's to-dos read one language each. en and ru are the texts of before
// the keyed catalogue; de is German throughout (its filler for the recipients too), with the date
// day first; a locale without texts reads English.
func TestToDoTexts(t *testing.T) {
	day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ locale, title, notesPrefix string }{
		{"en", "Emergency binder opens to the other members of your household on 3 Dec 2026",
			"You have not opened Lifeholder for a while; after 30 days without you"},
		{"ru", "Папка на случай ЧП откроется (другим членам семьи) 03.12.2026",
			"Вы давно не открывали Lifeholder: через 30 дн. без вас"},
		{"de", "Der Notfallordner öffnet sich für die anderen Mitglieder Ihres Haushalts am 03.12.2026",
			"Sie haben Lifeholder eine Weile nicht geöffnet; nach 30 Tagen ohne Sie"},
		{"nl", "Emergency binder opens to the other members of your household on 3 Dec 2026",
			"You have not opened Lifeholder for a while"},
	} {
		title, notes := warnText(tc.locale, "", day, 30)
		if title != tc.title || !strings.HasPrefix(notes, tc.notesPrefix) {
			t.Errorf("%s: %q / %q", tc.locale, title, notes)
		}
	}
	if title, notes := releasedText("de", "Alex", 30); title != "Der Notfallordner von Alex ist geöffnet" ||
		!strings.HasPrefix(notes, "Alex hat Lifeholder seit 30 Tagen nicht geöffnet") || !strings.HasSuffix(notes, "wenn Alex die App öffnet.") {
		t.Errorf("released de: %q / %q", title, notes)
	}
	if title, notes := returnedText("ru", "Alex", day); title != "Папка на случай ЧП была открыта (Alex) с 03.12.2026" ||
		!strings.Contains(notes, "были видны (Alex)") {
		t.Errorf("returned ru: %q / %q", title, notes)
	}
	if title, _ := reviewText("en"); title != "Review the emergency binder" {
		t.Errorf("review en: %q", title)
	}
	if title, _ := reviewText("de"); title != "Notfallordner überprüfen" {
		t.Errorf("review de: %q", title)
	}
}
