package permits

import (
	"testing"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
)

// The statutes and Berlin's office are data (legal/permits, regions/DE-BE): the page cites the same
// list as before the move, Berlin's office for a Berlin household only.
func TestSources(t *testing.T) {
	be := de.Sources("DE-BE")
	keys := make([]string, len(be))
	for i, s := range be {
		keys[i] = s.Key
	}
	want := []string{"aufenthg_9", "aufenthg_18c", "aufenthg_2", "aufenthg_51", "aufenthg_81", "aufenthv_56", "stag_10",
		"stag_12b", "sgb6_1", "fev_24a", "berlin_lea"}
	if len(keys) != len(want) {
		t.Fatalf("sources %v", keys)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("sources %v, want %v", keys, want)
		}
	}
	if be[10].URL != "https://www.berlin.de/einwanderung/termine/termin-vereinbaren/" {
		t.Errorf("berlin_lea %+v", be[10])
	}
	if by := de.Sources("DE-BY"); len(by) != 10 {
		t.Errorf("Bavaria cites Berlin's office: %v", by)
	}
}

// A residence title is due eight weeks before it ends: Berlin's office's practice (data), and the
// same without an office note.
func TestRenewalDue(t *testing.T) {
	end := d(2027, 6, 30)
	for _, region := range []string{"DE-BE", "DE-BY"} {
		got, ok := de.RenewalDue(Document{Kind: KindResidencePermit}, end, region)
		if !ok || !got.Equal(d(2027, 5, 5)) {
			t.Errorf("%s: %v %v", region, got, ok)
		}
	}
	if got, _ := de.RenewalDue(Document{Kind: KindPassport}, end, "DE-BE"); !got.Equal(d(2026, 12, 30)) {
		t.Errorf("passport %v", got)
	}
	if _, ok := de.RenewalDue(Document{Kind: KindPINLetter}, end, "DE-BE"); ok {
		t.Error("a PIN letter has no renewal")
	}
}

// The ru add-on's script (residencelaw/addon_ru.go) gives the patterns their Russian alternatives:
// without it they are the German and English ones alone.
func TestScriptAlternatives(t *testing.T) {
	if scriptWords([]string{"паспорт"}) != "паспорт|" || scriptAlt(nil) != "" || scriptLabel(nil) != "" {
		t.Error("alternatives")
	}
	if !rePassportWord.MatchString("ПАСПОРТ") || !reNamePassport.MatchString("Surname: МУСТЕРФРАУ / MUSTERFRAU Имя / Given names: ЕРИКА") {
		t.Error("the registered Cyrillic script is not in the patterns")
	}
	if len(residencelaw.Scripts()) == 0 || residencelaw.Transliterate("Ерика") != "Erika" {
		t.Error("the ru add-on's script is not registered")
	}
}
