package tax

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Cross-track checks of the integration of §9.34 Nebenkosten, §9.35 Unterhalt, §9.36 medical,
// §9.37 Bescheid and §9.38 trips: the tracks were built in parallel against the same registry,
// sheet catalogue and calculation.

// Every rule id is registered once, each track keeps to its own range, and the tracks' variant
// lists (merged into TestTextsComplete) never overwrite each other.
func TestTracksRuleRegistry(t *testing.T) {
	seen := map[string]int{}
	for _, r := range Rules() {
		seen[r.ID]++
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("rule %s registered %d times", id, n)
		}
	}
	tracks := []struct {
		name     string
		lo, hi   int
		variants map[string][]string
	}{
		{"nebenkosten", 80, 84, nebenkostenRuleVariants},
		{"unterhalt", 85, 89, unterhaltRuleVariants},
		{"medical", 90, 94, medicalRuleVariants},
		{"bescheid", 95, 99, bescheidRuleVariants},
		{"trips", 100, 104, tripRuleVariants},
	}
	owner := map[string]string{}
	for _, tr := range tracks {
		for n := tr.lo; n <= tr.hi; n++ {
			id := fmt.Sprintf("R%03d", n)
			if seen[id] != 1 {
				t.Errorf("%s: rule %s not registered", tr.name, id)
			}
			if _, ok := tr.variants[id]; !ok {
				t.Errorf("%s: rule %s has no variant list (texts unchecked)", tr.name, id)
			}
		}
		for id := range tr.variants {
			if prev, ok := owner[id]; ok {
				t.Errorf("rule %s listed by both %s and %s", id, prev, tr.name)
			}
			owner[id] = tr.name
			var n int
			if _, err := fmt.Sscanf(id, "R%03d", &n); err != nil || n < tr.lo || n > tr.hi {
				t.Errorf("%s lists %s outside its range R%03d–R%03d", tr.name, id, tr.lo, tr.hi)
			}
		}
	}
	// Each track's variants have ru and en texts (TestTextsComplete reads the merged list; this
	// fails loudly if a track's list was dropped from it).
	for _, id := range slices.Sorted(maps.Keys(owner)) {
		if _, ok := workRuleVariants[id]; !ok && medicalRuleVariants[id] == nil && bescheidRuleVariants[id] == nil {
			t.Errorf("rule %s is missing from the texts completeness list", id)
		}
	}
}

// The sheet catalogue of every year has each field once per Anlage, and no Kennzahl twice in one
// Anlage: two tracks never fill the same box.
func TestTracksSheetCatalogue(t *testing.T) {
	for year, fs := range fieldsByYear {
		keys, kzs := map[string]bool{}, map[string]string{}
		for _, f := range fs {
			k := string(f.form) + "/" + f.key
			if keys[k] {
				t.Errorf("%d: field %s twice", year, k)
			}
			keys[k] = true
			if f.kz == "" {
				continue
			}
			kk := string(f.form) + "/" + f.kz
			// Anlage N 2025 has Kz 110 twice, in two sections: Zeile 5 (Bruttoarbeitslohn, 47/48)
			// and Zeile 29 (Arbeitstage, Werbungskosten 87/88).
			if kk == "N/110" && f.key == "arbeitstage" {
				continue
			}
			if prev, ok := kzs[kk]; ok {
				t.Errorf("%d: Kennzahl %s used by %s and %s", year, kk, prev, f.key)
			}
			kzs[kk] = f.key
		}
		for _, want := range []string{"N/reise_summe", "AgB/krankheitskosten", "AgB/pflege_pauschbetrag",
			"Unterhalt/unterhalt", "Haushaltsnahe/handwerker"} {
			if !keys[want] {
				t.Errorf("%d: field %s missing from the catalogue", year, want)
			}
		}
	}
}

// One household year with an item of every track: each item lands on its own line only (a trips
// part also in the Reisekosten total), and no line appears twice.
func TestTracksSheetEachItemOnce(t *testing.T) {
	s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household), employee(spouseID, "50000", scope.Household))
	s.Viewer = ownerID
	me := uid(ownerID)
	item := func(cat Category, desc, amount string, person *uuid.UUID, origin, originKey, kz string) Item {
		return Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: person, Category: cat, Description: desc,
			Amount: dec(amount), DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: scope.Private,
			Origin: origin, OriginKey: originKey, Kz: kz, CreatedAt: today}
	}
	nk := item(CatHandwerker, "Nebenkosten §35a", "180", nil, "rule:R080", "nk:1", "")
	nk.LabourAmount = ptr(dec("180"))
	reg := item(CatHaushaltsnah, "Fensterputzer", "120", nil, "rule:R040", "purchase:p:1", "")
	reg.LabourAmount = ptr(dec("120"))
	items := map[string]Item{
		"nebenkosten": nk,
		"register35a": reg,
		"unterhalt":   item(CatUnterhalt, "Unterhalt", "5000", me, "rule:R086", "u:1", ""),
		"krankheit":   item(CatKrankheit, "Zahnarzt", "7000", me, "rule:R090", "purchase:m:1", ""),
		"pflege":      item(CatPflege, "PG 3", "1100", me, "rule:R093", "care:1", ""),
		"spende":      item(CatSpende, "UNICEF", "100", nil, "rule:R088", "transaction:d", ""),
		"trip":        item(CatWKOther, "Bahn", "240", me, originTrips, TripItemKey(ownerID, "fahrt"), "410"),
		"wk":          item(CatWKOther, "Kontoführung", "16", me, "manual", "", ""),
	}
	for _, it := range items {
		s.Items = append(s.Items, it)
	}
	sh := BuildSheet(NewRuleContext(s), nil)
	type lineKey struct {
		form   Form
		person uuid.UUID
		field  string
	}
	lines := map[lineKey]bool{}
	cited := map[uuid.UUID][]string{}
	for _, l := range sh.Lines {
		k := lineKey{l.Form, uuid.Nil, l.Field}
		if l.Person != nil {
			k.person = *l.Person
		}
		if lines[k] {
			t.Errorf("line %s/%s for %s twice", l.Form, l.Field, k.person)
		}
		lines[k] = true
		for _, c := range l.Sources {
			if c.Kind != "evidence" {
				continue
			}
			for _, it := range items {
				if c.Ref == evidenceCite(SubjectItem, it.ID, "").Ref {
					cited[it.ID] = append(cited[it.ID], string(l.Form)+"/"+l.Field)
				}
			}
		}
	}
	want := map[string][]string{
		"nebenkosten": {"Haushaltsnahe/handwerker"},
		"register35a": {"Haushaltsnahe/haushaltsnah"},
		"unterhalt":   {"Unterhalt/unterhalt"},
		"krankheit":   {"AgB/krankheitskosten"},
		"pflege":      {"AgB/pflege_pauschbetrag"},
		"spende":      {"Sonderausgaben/spenden"},
		"trip":        {"N/reise_fahrt", "N/reise_summe"},
		"wk":          {"N/weitere_wk"},
	}
	for name, it := range items {
		got := cited[it.ID]
		sort.Strings(got)
		if !slices.Equal(got, want[name]) {
			t.Errorf("%s item on %v, want %v", name, got, want[name])
		}
	}
}

// Unterhalt (§33a) and Krankheitskosten (§33) both come off the Gesamtbetrag der Einkünfte in
// both variants: the merged calculation keeps each deduction.
func TestTracksUnterhaltAndMedicalInCompute(t *testing.T) {
	uh := Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Category: CatUnterhalt, Description: "Unterhalt",
		Amount: dec("4000"), DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: scope.Household, CreatedAt: today}
	med := medItem(ownerID, uid(ownerID), "8000", scope.Private)
	s := medSnap()
	base := Compute(s.Params, medSnap().Input())
	onlyU := Compute(s.Params, medSnap(uh).Input())
	onlyM := Compute(s.Params, medSnap(med).Input())
	both := Compute(s.Params, medSnap(uh, med).Input())
	for name, v := range map[string][4]Variant{
		"joint":    {*base.Joint, *onlyU.Joint, *onlyM.Joint, *both.Joint},
		"separate": {base.Separate, onlyU.Separate, onlyM.Separate, both.Separate},
	} {
		zve := func(x Variant) (sum decimal.Decimal) {
			if len(x.PerPerson) > 0 && name == "separate" {
				for _, p := range x.PerPerson {
					sum = sum.Add(p.ZvE)
				}
				return sum
			}
			return x.ZvE
		}
		dU := zve(v[0]).Sub(zve(v[1]))
		dM := zve(v[0]).Sub(zve(v[2]))
		dB := zve(v[0]).Sub(zve(v[3]))
		if !dU.IsPositive() || !dM.IsPositive() {
			t.Fatalf("%s: unterhalt lowers ZvE by %s, medical by %s", name, dU, dM)
		}
		if diff := dB.Sub(dU.Add(dM)).Abs(); diff.GreaterThan(dec("2")) {
			t.Errorf("%s: both lower ZvE by %s, separately %s + %s", name, dB, dU, dM)
		}
	}
}
