package tax

import (
	"slices"
	"testing"
)

// kzSharedOK lists the Kennzahlen a form itself prints on more than one line, with the fields that
// may share them. Anlage N 2025 numbers the Wege lines 110–115 again (sheet_kz.go): Zeile 5
// Bruttoarbeitslohn and Zeile 29 «aufgesucht an Tagen» are both Kz 110.
var kzSharedOK = map[int]map[Form]map[string][]string{
	2025: {FormN: {"110": {"arbeitstage", "brutto"}}},
	2026: {FormN: {"110": {"arbeitstage", "brutto"}}},
}

// TestSheetKennzahlenUnique: no two fields of one form and year carry the same Kennzahl, in the
// Person A or the Person B column, except the documented cases of kzSharedOK.
func TestSheetKennzahlenUnique(t *testing.T) {
	for year, fs := range fieldsByYear {
		byKz := map[Form]map[string][]string{}
		note := func(form Form, kz, key string) {
			if kz == "" {
				return
			}
			if byKz[form] == nil {
				byKz[form] = map[string][]string{}
			}
			if !slices.Contains(byKz[form][kz], key) {
				byKz[form][kz] = append(byKz[form][kz], key)
			}
		}
		for _, f := range fs {
			note(f.form, f.kz, f.key)
			if info, ok := kzByYear[year][f.form][f.key]; ok {
				note(f.form, info.b, f.key)
			}
		}
		for form, m := range byKz {
			for kz, keys := range m {
				if len(keys) < 2 {
					continue
				}
				slices.Sort(keys)
				if !slices.Equal(keys, kzSharedOK[year][form][kz]) {
					t.Errorf("%d %s: Kz %s shared by %v", year, form, kz, keys)
				}
			}
		}
	}
	// Every allowed pair still exists: a stale entry would hide a later collision.
	for year, forms := range kzSharedOK {
		for form, m := range forms {
			for kz, keys := range m {
				for _, k := range keys {
					i := slices.IndexFunc(fieldsByYear[year], func(f field) bool { return f.form == form && f.key == k })
					if i < 0 || fieldsByYear[year][i].kz != kz {
						t.Errorf("%d %s: kzSharedOK %s/%s is stale", year, form, kz, k)
					}
				}
			}
		}
	}
}

// TestSheetKennzahlenAnlageN2025 pins the Anlage N 2025 Kennzahlen to the Vordruck (sheet_kz.go).
func TestSheetKennzahlenAnlageN2025(t *testing.T) {
	want := map[string]string{
		"brutto": "110", "lohnsteuer": "140", "soli": "150", "kist": "142",
		"arbeitstage": "110", "entfernung_km": "111", "oepnv_kosten": "114",
		"ag_fahrtkosten": "290", "ag_fahrtkosten_pauschal": "295", "gewerkschaft": "310", "arbeitsmittel": "320",
		"arbeitszimmer": "325", "homeoffice_tage": "335", "fortbildung": "330", "weitere_wk": "380",
		"reise_summe": "410", "reise_ag_ersatz": "420", "vma_8h": "470", "vma_anab": "471", "vma_24h": "472",
		"vma_kuerzung": "473", "vma_ausland": "474", "vma_ag_ersatz": "490",
	}
	got := map[string]string{}
	for _, f := range fieldsByYear[2025] {
		if f.form == FormN && f.kz != "" {
			got[f.key] = f.kz
		}
	}
	for k, kz := range want {
		if got[k] != kz {
			t.Errorf("Anlage N 2025 %s: Kz %q, want %q", k, got[k], kz)
		}
		if _, ok := kz2025[FormN][k]; !ok && k != "arbeitszimmer" {
			t.Errorf("Anlage N 2025 %s: not in kz2025", k)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("Anlage N 2025 %s (Kz %s): not pinned here", k, got[k])
		}
	}
}
