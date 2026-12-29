package documents

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BillDocuments: one lookup for several numbers names which ones each bill contains; short or wordy
// numbers are no needles, and a private bill stays its owner's.
func TestBillDocuments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extract := func(s scope.Scope, d Document, js string) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), docType: ptr("invoice"), provider: "fake", model: "fake"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := f.hh.A, f.hh.B
	strom := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, strom, `{"doc_type":"invoice","title":"Jahresabrechnung Strom","date":"2026-02-01",
		"full_text":"Zählernummer 1ESY 0012 3456\nKundennummer 88 001 234"}`)
	gas := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, gas, `{"doc_type":"invoice","title":"Gas","date":"2026-02-01","full_text":"Zähler 7GAS990011 Abschlag 12345"}`)
	other := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, other, `{"doc_type":"invoice","title":"Maler","date":"2026-02-01","full_text":"Rechnung 12345 Malerarbeiten"}`)

	got, err := f.svc.BillDocuments(ctx, a, []string{"1ESY00123456", "8800 1234", "7gas990011", "12345", "Kunde-AB"})
	if err != nil {
		t.Fatal(err)
	}
	m := map[string][]string{}
	for _, d := range got {
		m[d.Title] = d.Matched
	}
	if len(got) != 2 || len(m["Jahresabrechnung Strom"]) != 2 || len(m["Gas"]) != 1 || m["Gas"][0] != "7gas990011" {
		t.Errorf("bills %+v", m)
	}
	gotB, err := f.svc.BillDocuments(ctx, b, []string{"1esy00123456", "7gas990011"})
	if err != nil || len(gotB) != 1 || gotB[0].ID != strom.ID {
		t.Errorf("spouse: %+v %v", gotB, err)
	}
}
