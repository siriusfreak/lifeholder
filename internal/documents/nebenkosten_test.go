package documents

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// StatementDocuments: the caller's own Neben-/Betriebs-/Heizkostenabrechnungen by title or the head
// of the transcription; a lease that mentions the word in its body, other documents and the
// spouse's statements (even shared) are left out.
func TestStatementDocuments(t *testing.T) {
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
	bk := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, bk, `{"doc_type":"invoice","title":"Betriebskostenabrechnung 2025","date":"2026-03-15","issuer":{"name":"HV Muster"},
		"amounts":{"total":"150.48"},"line_items":[{"desc":"Hausmeister","amount":"362.50"}],
		"full_text":"Betriebskostenabrechnung 2025\nHausmeister 362,50 €"}`)
	heiz := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, heiz, `{"doc_type":"other","title":"Abrechnung","date":"2026-04-01","full_text":"Heiz- und Betriebskosten für 2025\nWartung 20,00"}`)
	lease := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, lease, `{"doc_type":"contract","title":"Mietvertrag","full_text":"Mietvertrag ... `+
		`Über die Vorauszahlungen wird jährlich mit der Betriebskostenabrechnung abgerechnet."}`)
	other := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, other, `{"doc_type":"invoice","title":"Rechnung Maler","full_text":"Malerarbeiten 600,00"}`)
	spouse := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, spouse, `{"doc_type":"invoice","title":"Nebenkostenabrechnung 2025","full_text":"Nebenkostenabrechnung"}`)

	got, err := f.svc.StatementDocuments(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]StatementDocument{}
	for _, d := range got {
		ids[d.ID] = d
	}
	if len(got) != 2 {
		t.Fatalf("got %d statements: %+v", len(got), got)
	}
	d, ok := ids[bk.ID]
	if !ok || d.Issuer != "HV Muster" || d.Title != "Betriebskostenabrechnung 2025" || d.IssuedOn == nil || d.IssuedOn.Format("2006-01-02") != "2026-03-15" ||
		len(d.Items) != 1 || d.Text == "" || d.Visibility != scope.Private {
		t.Errorf("statement: %+v", d)
	}
	if _, ok := ids[heiz.ID]; !ok {
		t.Error("Heiz- und Betriebskosten not found")
	}
	gotB, err := f.svc.StatementDocuments(ctx, b)
	if err != nil || len(gotB) != 1 || gotB[0].ID != spouse.ID {
		t.Errorf("spouse: %+v %v", gotB, err)
	}
}
