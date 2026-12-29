package documents

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestIdentityDocuments: only the caller's own extracted documents that name an identity document come,
// never the spouse's (even a shared one).
func TestIdentityDocuments(t *testing.T) {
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
	card := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, card, `{"doc_type":"other","date":"2024-12-19","title":"Aufenthaltstitel","issuer":{"name":"LEA"},
		"full_text":"ART DES TITELS/TYPE OF PERMIT NIEDERLASSUNGSERLAUBNIS"}`)
	receipt := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, receipt, `{"doc_type":"receipt","date":"2026-11-01","full_text":"Brot 2,50"}`)
	egk := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, egk, `{"doc_type":"insurance","title":"Gesundheitskarte","full_text":"9. Ablaufdatum 13/07/2027"}`)
	spouse := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, spouse, `{"doc_type":"other","full_text":"Date of expiry 11.04.2032 passport"}`)

	got, err := f.svc.IdentityDocuments(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]IdentityDocument{}
	for _, d := range got {
		ids[d.ID.String()] = d
	}
	if len(got) != 2 || ids[card.ID.String()].Issuer != "LEA" || ids[card.ID.String()].Date == nil || ids[egk.ID.String()].Text == "" {
		t.Fatalf("own = %+v", got)
	}
	if got, _ := f.svc.IdentityDocuments(ctx, b); len(got) != 1 || got[0].ID != spouse.ID {
		t.Errorf("spouse = %+v", got)
	}
}
