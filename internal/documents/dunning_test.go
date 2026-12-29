package documents

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DunningDocuments: the caller's own extracted documents that name a dunning word in the title or
// the head of the transcription; other documents and the spouse's (even shared) are left out.
func TestDunningDocuments(t *testing.T) {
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
	ink := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, ink, `{"doc_type":"other","title":"Zahlungsaufforderung","date":"2026-11-03","issuer":{"name":"Musterinkasso GmbH"},
		"amounts":{"total":"198.50"},"deadline":"2026-11-17","full_text":"Musterinkasso GmbH\nHauptforderung 89,90 €"}`)
	mahn := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, mahn, `{"doc_type":"invoice","title":"2. Mahnung","full_text":"2. Mahnung\nOffener Betrag 10,00 €"}`)
	other := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, other, `{"doc_type":"invoice","title":"Rechnung Maler","full_text":"Malerarbeiten 600,00"}`)
	spouse := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, spouse, `{"doc_type":"other","title":"Letzte Mahnung","full_text":"Letzte Mahnung"}`)

	got, err := f.svc.DunningDocuments(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]DunningDocument{}
	for _, d := range got {
		ids[d.ID] = d
	}
	if len(got) != 2 {
		t.Fatalf("got %d: %+v", len(got), got)
	}
	d, ok := ids[ink.ID]
	if !ok || d.Issuer != "Musterinkasso GmbH" || d.Title != "Zahlungsaufforderung" || d.Date == nil || d.Total == nil ||
		d.Total.String() != "198.5" || d.Deadline == nil || d.Deadline.Format("2006-01-02") != "2026-11-17" || d.Text == "" {
		t.Errorf("inkasso: %+v", d)
	}
	if _, ok := ids[mahn.ID]; !ok {
		t.Error("the Mahnung is missing")
	}
	if got, _ := f.svc.DunningDocuments(ctx, b); len(got) != 1 || got[0].ID != spouse.ID {
		t.Errorf("spouse: %+v", got)
	}
}
