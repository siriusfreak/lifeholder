package documents

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDeadlineDocuments(t *testing.T) {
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
	letter := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, letter, `{"doc_type":"contract","date":"2026-11-01","deadline":"2026-12-15","action_required":"Unterschreiben","full_text":"Bitte"}`)
	bescheid := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, bescheid, `{"doc_type":"tax_notice","date":"2026-11-19","deadline":"not a date","action_required":null,"full_text":"Einspruch"}`)
	plain := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, plain, `{"doc_type":"receipt","date":"2026-11-01","deadline":null,"action_required":"","full_text":"Brot"}`)
	spouse := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, spouse, `{"doc_type":"other","date":"2026-11-01","deadline":"2026-12-01","action_required":"x","full_text":"Vorauszahlung"}`)
	spousePrivate := f.upload(t, b, uniquePDF(), scope.Private)
	extract(b, spousePrivate, `{"doc_type":"other","date":"2026-11-01","deadline":"2026-12-01","action_required":"x","full_text":""}`)

	own, err := f.svc.DeadlineDocuments(ctx, a, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 2 {
		t.Fatalf("own = %+v", own)
	}
	for _, d := range own {
		switch d.ID {
		case letter.ID:
			if d.Deadline == nil || d.Deadline.Format(time.DateOnly) != "2026-12-15" || d.ActionRequired != "Unterschreiben" || d.Visibility != scope.Private {
				t.Errorf("letter = %+v", d)
			}
		case bescheid.ID:
			if d.Deadline != nil || d.DocType != "tax_notice" || d.Date == nil || d.Text != "Einspruch" {
				t.Errorf("bescheid = %+v", d)
			}
		default:
			t.Errorf("unexpected %+v", d)
		}
	}
	all, err := f.svc.DeadlineDocuments(ctx, a, false)
	if err != nil || len(all) != 3 {
		t.Fatalf("visible = %d %v", len(all), err)
	}
	for _, d := range all {
		if d.ID == spousePrivate.ID {
			t.Error("spouse's private document visible")
		}
	}
}
