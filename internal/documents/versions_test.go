package documents

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func day(s string) *time.Time {
	t, _ := time.Parse(time.DateOnly, s)
	return &t
}

func TestVersionRefsAndKeys(t *testing.T) {
	refs := versionRefs("Allianz Versicherungs-AG\nVersicherungsnummer: AS-123/4567\nKundennummer 98765432\nSteuernummer 12/345/67890")
	if !slices.Equal(refs, []string{"AS1234567", "98765432", "1234567890"}) {
		t.Errorf("refs = %v", refs)
	}
	d := versionDoc{DocType: "insurance", Issuer: "Allianz Versicherungs-AG", Title: "Versicherungsschein Hausrat",
		Date: day("2026-01-01"), Refs: []string{"AS1234567"}}
	if k := versionKeys(d); len(k) != 1 || k[0] != "insurance|allianzversicherungs|AS1234567" {
		t.Errorf("keys = %v", k)
	}
	// A bill naming the policy is no new version of it; neither is a receipt or a dateless paper.
	for _, x := range []versionDoc{
		{DocType: "insurance", Issuer: "Allianz", Title: "Beitragsrechnung 2026", Date: day("2026-01-01"), Refs: []string{"AS1234567"}},
		{DocType: "receipt", Issuer: "Allianz", Title: "Police", Date: day("2026-01-01"), Refs: []string{"AS1234567"}},
		{DocType: "insurance", Issuer: "Allianz", Title: "Police", Refs: []string{"AS1234567"}},
		{DocType: "insurance", Issuer: "", Title: "Police", Date: day("2026-01-01"), Refs: []string{"AS1234567"}},
	} {
		if k := versionKeys(x); k != nil {
			t.Errorf("%+v: keys %v", x, k)
		}
	}
	// A Bescheid needs its year; the Vorauszahlungsbescheid of a year is no version of the assessment.
	b := versionDoc{DocType: "tax_notice", Issuer: "Finanzamt Mitte", Title: "Einkommensteuerbescheid", Date: day("2026-05-01"),
		Refs: []string{"1234567890"}}
	if versionKeys(b) != nil {
		t.Errorf("Bescheid without a year has keys")
	}
	b.TaxYear = "2025"
	vz := b
	vz.Title = "Bescheid über Vorauszahlungen"
	if a, c := versionKeys(b), versionKeys(vz); len(a) != 1 || len(c) != 1 || a[0] == c[0] {
		t.Errorf("assessment %v vs Vorauszahlung %v", a, c)
	}
}

func TestPlanVersions(t *testing.T) {
	id := func() uuid.UUID { return uuid.New() }
	a, b, c, same := id(), id(), id(), id()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	docs := []versionDoc{
		{ID: c, Date: day("2026-03-01"), CreatedAt: base},
		{ID: a, Date: day("2024-03-01"), CreatedAt: base},
		{ID: b, Date: day("2025-03-01"), CreatedAt: base},
		{ID: same, Date: day("2025-03-01"), CreatedAt: base.Add(time.Hour)},
	}
	keys := map[uuid.UUID][]string{a: {"k"}, b: {"k"}, c: {"k"}, same: {"k"}}
	plan := planVersions(docs, keys)
	// Each to the latest one dated before it; the same-day copy claims nothing from b, and the chain
	// never branches: a goes to its earliest claimant only.
	if plan[c] != same && plan[c] != b {
		t.Errorf("c -> %v", plan[c])
	}
	n := 0
	for _, pred := range plan {
		if pred == a {
			n++
		}
	}
	if n != 1 {
		t.Errorf("a claimed %d times: %v", n, plan)
	}
	if _, ok := plan[a]; ok {
		t.Errorf("the oldest has a predecessor")
	}
}

func TestKeepOriginal(t *testing.T) {
	for title, want := range map[string]string{
		"Handschriftliches Testament":  "testament",
		"Erbvertrag Müller":            "will_notarial",
		"Notarielles Testament 2024":   "will_notarial",
		"Aufenthaltstitel Blaue Karte": "residence",
		"Geburtsurkunde mit Apostille": "civil_status",
		"Renteninformation 2026":       "pension",
		"Mietvertrag Wohnung":          "signed_contract",
		"Stromrechnung":                "",
	} {
		if got := KeepOriginal("other", title); got != want {
			t.Errorf("%q = %q, want %q", title, got, want)
		}
	}
	if KeepOriginal("contract", "Vertrag") != "signed_contract" {
		t.Errorf("contract")
	}
}

func TestDocumentVersionsAndOriginal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	extract := func(s scope.Scope, d Document, js string) {
		t.Helper()
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), docType: ptr("insurance"), provider: "fake", model: "fake"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	policy := func(date, title string) string {
		return `{"doc_type":"insurance","date":"` + date + `","title":"` + title + `","issuer":{"name":"HUK-COBURG","vat_id":null},
			"amounts":{"total":null,"currency":null,"vat":[]},"line_items":[],"full_text":"HUK-COBURG\nVersicherungsnummer 900/123456-X\n` + title + `"}`
	}
	old := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, old, policy("2024-11-01", "Versicherungsschein Kfz"))
	mid := f.upload(t, a, uniquePDF(), scope.Household)
	extract(a, mid, policy("2025-11-01", "Nachtrag zum Versicherungsschein"))
	cur := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, cur, policy("2026-11-01", "Versicherungsschein Kfz"))
	bill := f.upload(t, a, uniquePDF(), scope.Private)
	extract(a, bill, policy("2026-12-01", "Beitragsrechnung"))
	// The spouse's copy of a policy of the same number is never in A's chain.
	theirs := f.upload(t, b, uniquePDF(), scope.Household)
	extract(b, theirs, policy("2027-01-01", "Versicherungsschein Kfz"))

	n, err := f.svc.DetectVersions(ctx, a)
	if err != nil || n != 2 {
		t.Fatalf("detect = %d %v", n, err)
	}
	if again, err := f.svc.DetectVersions(ctx, a); err != nil || again != 0 {
		t.Fatalf("second run = %d %v", again, err)
	}
	v, err := f.svc.Versions(ctx, a, mid.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Chain) != 3 || v.Chain[0].ID != cur.ID || v.Chain[2].ID != old.ID || !v.Chain[0].Current || v.Chain[1].Current ||
		v.Chain[1].Source != "auto" {
		t.Fatalf("chain = %+v", v.Chain)
	}
	if slices.ContainsFunc(v.Candidates, func(c Version) bool { return c.ID == theirs.ID }) {
		t.Errorf("the spouse's document is a candidate")
	}
	// The list leaves replaced versions out on request and names the newer one.
	page, err := f.svc.List(ctx, a, ListFilter{Scope: ListMine, CurrentOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range page.Items {
		if d.ID == old.ID || d.ID == mid.ID {
			t.Errorf("replaced version %v listed", d.ID)
		}
	}
	all, err := f.svc.List(ctx, a, ListFilter{Scope: ListMine})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all.Items {
		if d.ID == old.ID && (d.SupersededBy == nil || *d.SupersededBy != mid.ID) {
			t.Errorf("old superseded by %v", d.SupersededBy)
		}
	}
	// The spouse sees the shared part of the chain only: cur is private.
	sv, err := f.svc.Versions(ctx, b, old.ID)
	if err != nil || len(sv.Chain) != 2 || sv.Candidates != nil {
		t.Fatalf("spouse chain = %+v %v", sv, err)
	}

	// By hand: unlink cur, the detection leaves it alone afterwards.
	if _, err := f.svc.SetSupersedes(ctx, a, cur.ID, nil); err != nil {
		t.Fatal(err)
	}
	if n, err := f.svc.DetectVersions(ctx, a); err != nil || n != 0 {
		t.Fatalf("detect after unlink = %d %v", n, err)
	}
	// A loop is refused, and so is the spouse and a cross-owner link.
	if _, err := f.svc.SetSupersedes(ctx, a, old.ID, &mid.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("loop err = %v", err)
	}
	if _, err := f.svc.SetSupersedes(ctx, b, mid.ID, &old.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse err = %v", err)
	}
	if _, err := f.svc.SetSupersedes(ctx, b, theirs.ID, &old.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("cross-owner err = %v", err)
	}
	// Linking cur to old takes old from mid (an auto link) and locks cur.
	if _, err := f.svc.SetSupersedes(ctx, a, cur.ID, &old.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, a, mid.ID)
	if err != nil || got.SupersedesID != nil {
		t.Errorf("mid still supersedes %v (%v)", got.SupersedesID, err)
	}

	// Where the original is: owner only, trimmed, cleared by "".
	loc := "  Ordner Versicherungen, Fach 3 "
	d, err := f.svc.Update(ctx, a, old.ID, Patch{OriginalLocation: &loc})
	if err != nil || d.OriginalLocation == nil || *d.OriginalLocation != "Ordner Versicherungen, Fach 3" {
		t.Fatalf("location = %v %v", d.OriginalLocation, err)
	}
	if _, err := f.svc.Update(ctx, b, old.ID, Patch{OriginalLocation: &loc}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse sets location: %v", err)
	}
	empty := ""
	if d, err := f.svc.Update(ctx, a, old.ID, Patch{OriginalLocation: &empty}); err != nil || d.OriginalLocation != nil {
		t.Errorf("cleared = %v %v", d.OriginalLocation, err)
	}
	// Deleting a version un-links its successor (FK SET NULL).
	if err := f.svc.Delete(ctx, a, old.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Get(ctx, a, cur.ID); err != nil || got.SupersedesID != nil {
		t.Errorf("after delete: %v %v", got.SupersedesID, err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestCaseRefs(t *testing.T) {
	refs := caseRefs("Polizei Berlin\nAktenzeichen: 123/26 VU-4567\nSchadennummer: KS-2026-00981\n" +
		"Kassenzeichen 5501.2026.4711\nSteuernummer 27/123/45678\nVersicherungsnummer 12 010190 M 123\nIhr Zeichen: ab")
	kinds := map[string]string{}
	for _, r := range refs {
		kinds[r.Kind] = r.Value
	}
	want := map[string]string{"aktenzeichen": "12326VU4567", "claim": "KS202600981", "kassenzeichen": "550120264711",
		"tax_number": "2712345678", "pension_number": "12010190M123"}
	for k, v := range want {
		if kinds[k] != v {
			t.Errorf("%s = %q, want %q (all %+v)", k, kinds[k], v, refs)
		}
	}
	if len(caseRefs("Kundennummer 1234567 Rechnungsnummer RE-1")) != 0 {
		t.Errorf("customer and invoice numbers are no case references")
	}
}

// Regression: the Aktenzeichen pattern allows spaces and swallowed the words after the number.
func TestCaseRefsStopAtWords(t *testing.T) {
	for text, want := range map[string]string{
		"Aktenzeichen: 12 C 345/26 Datum 03.05.2026":        "12C34526",
		"Aktenzeichen: 12 C 345/26 03.05.2026":              "12C34526",
		"Unser Zeichen: AB-4711 Ihre Nachricht vom 1.2.":    "AB4711",
		"Geschäftszeichen: L 2 R 345/24 AG Berlin":          "L2R34524",
		"Aktenzeichen: 12 C 345/26\nDatum 03.05.2026":       "12C34526",
		"Az.: 3 O 123/25 Landgericht Berlin, Tegeler Weg 1": "3O12325",
	} {
		refs := caseRefs(text)
		if len(refs) != 1 || refs[0].Kind != "aktenzeichen" || refs[0].Value != want {
			t.Errorf("%q = %+v, want %s", text, refs, want)
		}
	}
}

// Regression: a shared newer version named its older private one in supersedes_id, so the spouse
// learned that a hidden document exists.
func TestSupersedesHidesInvisibleOlder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	policy := func(date string) string {
		return `{"doc_type":"insurance","date":"` + date + `","title":"Versicherungsschein Hausrat","issuer":{"name":"HUK-COBURG","vat_id":null},
			"amounts":{"total":null,"currency":null,"vat":[]},"line_items":[],"full_text":"HUK-COBURG\nVersicherungsnummer 900/777777-X"}`
	}
	extract := func(d Document, js string) {
		t.Helper()
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return storeExtraction(ctx, tx, d.ID, extractionResult{json: []byte(js), docType: ptr("insurance"), provider: "fake", model: "fake"})
		}); err != nil {
			t.Fatal(err)
		}
	}
	old := f.upload(t, a, uniquePDF(), scope.Private)
	extract(old, policy("2024-11-01"))
	cur := f.upload(t, a, uniquePDF(), scope.Household)
	extract(cur, policy("2025-11-01"))
	if n, err := f.svc.DetectVersions(ctx, a); err != nil || n != 1 {
		t.Fatalf("detect = %d %v", n, err)
	}
	if d, err := f.svc.Get(ctx, a, cur.ID); err != nil || d.SupersedesID == nil || *d.SupersedesID != old.ID {
		t.Fatalf("owner supersedes = %v %v", d.SupersedesID, err)
	}
	if d, _, err := f.svc.Detail(ctx, b, cur.ID); err != nil || d.SupersedesID != nil {
		t.Errorf("spouse detail supersedes = %v %v", d.SupersedesID, err)
	}
	page, err := f.svc.List(ctx, b, ListFilter{Scope: ListAll})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range page.Items {
		if d.ID == cur.ID && d.SupersedesID != nil {
			t.Errorf("spouse list supersedes = %v", d.SupersedesID)
		}
	}
}
