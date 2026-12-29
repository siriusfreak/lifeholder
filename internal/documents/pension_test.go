package documents

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PensionDocuments: the caller's own DRV letters by title or the head of the transcription; other
// documents and the spouse's letters (even shared) are left out.
func TestPensionDocuments(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extract := func(s scope.Scope, d Document, js string) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), provider: "fake", model: "fake"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, b := f.hh.A, f.hh.B
	info := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, info, `{"doc_type":"other","title":"Renteninformation 2026","date":"2026-06-12",
		"full_text":"Deutsche Rentenversicherung\nRenteninformation 2026\nbereits erreichte Rentenanwartschaft 612,04 Euro"}`)
	verlauf := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, verlauf, `{"doc_type":"other","title":"Scan","full_text":"Versicherungsverlauf\n01.01.2020 - 31.12.2020 Pflichtbeitragszeit"}`)
	other := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, other, `{"doc_type":"invoice","title":"Rechnung","full_text":"Malerarbeiten 600,00"}`)
	spouse := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, spouse, `{"doc_type":"other","title":"Renteninformation","full_text":"Renteninformation"}`)

	got, err := f.svc.PensionDocuments(ctx, a)
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v %v", got, err)
	}
	if got[0].ID != info.ID || got[0].IssuedOn == nil || got[0].IssuedOn.Format("2006-01-02") != "2026-06-12" ||
		got[0].Title != "Renteninformation 2026" || got[0].Text == "" || got[1].ID != verlauf.ID {
		t.Errorf("letters %+v", got)
	}
	if gotB, err := f.svc.PensionDocuments(ctx, b); err != nil || len(gotB) != 1 || gotB[0].ID != spouse.ID {
		t.Errorf("spouse %+v %v", gotB, err)
	}
}
