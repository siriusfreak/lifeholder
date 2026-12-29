package documents

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The module's tests run with the German pack's documents catalogues, read from the pack's data
// folder (a core package never imports a pack; ADR 0004 §6), bound as the composition root binds
// them.
func init() {
	if err := UseCatalogs(germanCatalogs()); err != nil {
		panic(err)
	}
}

func germanCatalogs() *catalog.Set {
	s, err := catalog.Kinds.Load(os.DirFS("../../packs/de/data/documents"), "packs/de/data/documents/")
	if err != nil {
		panic(err)
	}
	return s
}

// withNeutralDocs runs the test on the country-neutral defaults (no pack).
func withNeutralDocs(t *testing.T) {
	t.Helper()
	prev := activeDocs.Load()
	if err := UseCatalogs(nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { activeDocs.Store(prev) })
}

// TestGermanDocumentsCatalogues: the German pack gives every pattern the readers use, the case
// references in their order.
func TestGermanDocumentsCatalogues(t *testing.T) {
	s := germanCatalogs()
	if got := s.Kinds(); !slices.Equal(got, []string{"documents.case_refs", "documents.patterns"}) {
		t.Errorf("kinds %v", got)
	}
	l := docLex()
	for key := range docPatterns {
		if _, ok := l.re[key]; !ok {
			t.Errorf("no pattern %s", key)
		}
	}
	var kinds []string
	for _, r := range l.caseRefs {
		kinds = append(kinds, r.kind)
	}
	if !slices.Equal(kinds, []string{"aktenzeichen", "claim", "file", "kassenzeichen", "tax_number", "pension_number"}) {
		t.Errorf("case reference kinds %v", kinds)
	}
}

// TestNeutralDocuments: without a pack no case reference or payment fact is read and the
// preselections of German letters find nothing, without asking the database.
func TestNeutralDocuments(t *testing.T) {
	withNeutralDocs(t)
	if got := caseRefs("Aktenzeichen: 12 C 345/26"); len(got) != 0 {
		t.Errorf("case refs %v", got)
	}
	var d PaymentDocument
	scanPaymentText(&d, "Rechnungsnummer: RE-2026-0042, bereits bezahlt mit PayPal, Karte endet auf 1234. DE89370400440532013000")
	if len(d.Refs) != 0 || d.PaymentHint != "" || d.PaidStated || d.CardLast4 != "" || len(d.IBANs) != 1 {
		t.Errorf("payment facts %+v", d)
	}
	if got := versionRefs("Kundennummer 123456789"); len(got) != 0 {
		t.Errorf("version refs %v", got)
	}
	s := &Service{} // no database: the readers return before a query
	ctx := context.Background()
	if ds, err := s.DunningDocuments(ctx, scope.Scope{}); err != nil || ds != nil {
		t.Errorf("dunning %v %v", ds, err)
	}
	if ds, err := s.PensionDocuments(ctx, scope.Scope{}); err != nil || ds != nil {
		t.Errorf("pension %v %v", ds, err)
	}
	if ds, err := s.StatementDocuments(ctx, scope.Scope{}); err != nil || ds != nil {
		t.Errorf("statements %v %v", ds, err)
	}
	if ds, err := s.IdentityDocuments(ctx, scope.Scope{}); err != nil || ds != nil {
		t.Errorf("identity %v %v", ds, err)
	}
}
