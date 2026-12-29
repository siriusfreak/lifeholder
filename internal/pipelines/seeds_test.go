package pipelines

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestTaxDeadlineSeedTitles(t *testing.T) {
	specs := append(append([]events.KindSpec(nil), testSpecs...),
		events.KindSpec{Kind: "tax.deadline_upcoming", SubjectKind: "tax_year", Description: "tax deadline"})
	cat, err := events.NewCatalog(specs...)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewCompiler(cat, testRegistry(t), BuiltinPayloads, nil, time.UTC, discard)
	if err != nil {
		t.Fatal(err)
	}
	var seed SystemRule
	for _, r := range SystemRules {
		if r.Key == "tax.deadline_upcoming" {
			seed = r
		}
	}
	tests := []struct {
		locale, kind, title, due string
		year                     int
		notes                    bool
	}{
		{"ru", "voluntary", "Подать декларацию (Antragsveranlagung, §46 Abs. 2 Nr. 8 EStG) — последний срок за 2022", "2026-12-31", 2022, true},
		{"en", "lst_ermaessigung", "Antrag auf Lohnsteuer-Ermäßigung (§39a EStG) for 2026", "2026-11-30", 2026, true},
		{"en", "vz_q4", "Einkommensteuer-Vorauszahlung IV/2026", "2026-12-10", 2026, false},
		{"ru", "filing", "Сдать налоговую декларацию (Abgabefrist, §149 AO) за 2026", "2027-08-02", 2026, false},
		{"en", "something_new", "Tax deadline: something_new 2026", "2027-01-01", 2026, false},
		// A German member's titles are German throughout (I4).
		{"de", "filing", "Steuererklärung abgeben (Abgabefrist, §149 AO) für 2026", "2027-08-02", 2026, false},
		{"de", "vz_q4", "Einkommensteuer-Vorauszahlung IV/2026", "2026-12-10", 2026, false},
		{"de", "something_new", "Steuerfrist: something_new 2026", "2027-01-01", 2026, false},
	}
	for _, tc := range tests {
		cp, err := c.Compile(seed.Draft(tc.locale))
		if err != nil {
			t.Fatalf("%s: %v", tc.locale, err)
		}
		e := events.Event{ID: uuid.New(), Kind: "tax.deadline_upcoming", SubjectKind: "tax_year", SubjectID: uuid.New(),
			Visibility: scope.Household, Origin: "system", CreatedAt: t0,
			Payload: json.RawMessage(`{"deadline_kind":"` + tc.kind + `","due":"` + tc.due + `","year":` + jsonInt(tc.year) + `}`)}
		owner := uuid.New()
		matched, steps, err := cp.evaluate(c.env(cp, e, owner, nil, t0), testRegistry(t))
		if err != nil || !matched {
			t.Fatalf("%s: matched=%v err=%v", tc.kind, matched, err)
		}
		var got map[string]any
		if err := json.Unmarshal(steps[0].Params, &got); err != nil {
			t.Fatal(err)
		}
		if got["title"] != tc.title || got["due"] != tc.due || got["dedupe_key"] != "tax:"+tc.kind+":"+jsonInt(tc.year) {
			t.Errorf("%s/%s: %v", tc.locale, tc.kind, got)
		}
		if (got["notes"] != "") != tc.notes {
			t.Errorf("%s notes = %q", tc.kind, got["notes"])
		}
	}
}

func jsonInt(n int) string { b, _ := json.Marshal(n); return string(b) }
