package finance

import (
	"context"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A merchant-wide correction must not carry the old category's tax tag onto the rule and every
// booking it re-categorises (§9.66, § 9 Abs. 1 Satz 3 Nr. 6 EStG).
func TestCategoryScopeDoesNotCarryOldTaxTag(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, giro, raw("2026-11-02", "-10.00", "AMAZON EU", "a"), raw("2026-11-03", "-20.00", "AMAZON EU", "b"))
	t1, t2 := f.find(t, A, giro.ID, "-10.00"), f.find(t, A, giro.ID, "-20.00")
	for _, x := range []Transaction{t1, t2} {
		f.setTx(t, A, x.ID, `merchant_key = 'amazon', merchant_name = 'Amazon', category_key = 'work.equipment',
			category_source = 'llm', category_confidence = 0.8, needs_review = false, tax_tag = 'werbungskosten',
			tax_tag_manual = false`)
	}
	// The drawer of the old version sent the booking's tag along untouched.
	old := TagWerbungskosten
	r, err := f.svc.CategorizeScoped(ctx, A, t1.ID, ScopeInput{Category: "shopping.online", TaxTag: &old,
		Scope: ScopeRetroactive})
	if err != nil || r.Rule == nil {
		t.Fatalf("scoped = %+v %v", r, err)
	}
	if r.Rule.TaxTag != "" || r.Transaction.TaxTag != "" {
		t.Fatalf("rule tag %q, booking tag %q: the old category's tag was carried", r.Rule.TaxTag, r.Transaction.TaxTag)
	}
	got, err := f.svc.GetTransaction(ctx, A, t2.ID)
	if err != nil || got.CategoryKey != "shopping.online" || got.TaxTag != "" {
		t.Fatalf("other booking = %q %q %v", got.CategoryKey, got.TaxTag, err)
	}

	// A tag the person picks for the new category is kept on the rule.
	pick := TagWerbungskosten
	f.setTx(t, A, t2.ID, `category_key = 'shopping', category_source = 'llm', tax_tag = NULL, tax_tag_manual = false`)
	r, err = f.svc.CategorizeScoped(ctx, A, t2.ID, ScopeInput{Category: "work.equipment", TaxTag: &pick, Scope: ScopeMerchant})
	if err != nil || r.Rule == nil || r.Rule.TaxTag != TagWerbungskosten {
		t.Fatalf("picked tag lost: %+v %v", r.Rule, err)
	}
}

// «This merchant from now on» updates an existing household rule without making it private or
// resetting its priority.
func TestCategoryScopeKeepsHouseholdRule(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	giro := f.account(t, A, "DE89370400440532013000", scope.Household)
	f.ingest(t, A, giro, raw("2026-11-02", "-10.00", "REWE Markt GmbH", "a"))
	t1 := f.find(t, A, giro.ID, "-10.00")
	f.setTx(t, A, t1.ID, `merchant_key = 'rewe', merchant_name = 'REWE', category_key = 'shopping', category_source = 'llm'`)
	rule, err := f.svc.CreateRule(ctx, A, Rule{Field: FieldMerchant, Op: OpEquals, Value: "rewe", CategoryKey: "groceries",
		Visibility: scope.Household, Priority: 7, Status: RuleActive})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.svc.PreviewCategoryScope(ctx, A, t1.ID, "groceries", "")
	if err != nil || p.ExistingRule == nil || p.ExistingRule.ID != rule.ID {
		t.Fatalf("preview = %+v %v", p, err)
	}
	r, err := f.svc.CategorizeScoped(ctx, A, t1.ID, ScopeInput{Category: "groceries", Scope: ScopeMerchant})
	if err != nil || r.Rule == nil || r.Rule.ID != rule.ID {
		t.Fatalf("scoped = %+v %v", r.Rule, err)
	}
	if r.Rule.Visibility != scope.Household || r.Rule.Priority != 7 {
		t.Fatalf("rule became vis=%s prio=%d", r.Rule.Visibility, r.Rule.Priority)
	}
	// Naming a visibility still changes it.
	r, err = f.svc.CategorizeScoped(ctx, A, t1.ID, ScopeInput{Category: "groceries", Scope: ScopeMerchant,
		RuleVisibility: scope.Private})
	if err != nil || r.Rule.Visibility != scope.Private || r.Rule.Priority != 7 {
		t.Fatalf("explicit visibility = %+v %v", r.Rule, err)
	}
}

// Rows left out after the preview stay out when the same file is uploaded again, and a new
// preview can bring them in (its counts are what the commit does).
func TestReimportKeepsExcludedRows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	rent := `SELECT count(*) FROM transactions WHERE amount = -1240`
	in := ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV), SkipRows: []int{2}, SkipRowsSet: true}
	first, created, err := f.svc.Import(ctx, A, in)
	if err != nil || !created || first.Imported != 2 {
		t.Fatalf("import = %+v %v", first, err)
	}
	// A plain upload (no preview) keeps the row out and answers the earlier import.
	again, created, err := f.svc.Import(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)})
	if err != nil || created || again.ID != first.ID || f.countRows(t, A, rent) != 0 {
		t.Fatalf("plain re-upload = %+v %v %v", again, created, err)
	}
	// The preview names the row as left out before (unticked in the UI).
	p, err := f.svc.PreviewImport(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)})
	if err != nil || p.Again == nil || p.Counts.New != 1 || p.Counts.Excluded != 1 || !p.Rows[2].Excluded {
		t.Fatalf("preview = %+v %v", p.Counts, err)
	}
	// Committing the preview as shown (the row still unticked) changes nothing.
	again, created, err = f.svc.Import(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV), SkipRows: []int{2},
		SkipRowsSet: true})
	if err != nil || created || f.countRows(t, A, rent) != 0 {
		t.Fatalf("commit unticked = %+v %v %v", again, created, err)
	}
	// Ticking it again imports it into the same import.
	again, created, err = f.svc.Import(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV), SkipRowsSet: true})
	if err != nil || !created || again.ID != first.ID || again.Imported != 3 || f.countRows(t, A, rent) != 1 {
		t.Fatalf("commit ticked = %+v %v %v", again, created, err)
	}
	p, err = f.svc.PreviewImport(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)})
	if err != nil || p.Counts.New != 0 || p.Counts.Excluded != 0 {
		t.Fatalf("preview after = %+v %v", p.Counts, err)
	}
}

// With rows too old the first time, moving the start date earlier brings those in on a plain
// re-upload, but never the rows the person left out.
func TestReimportOldRowsKeepsExcludedRows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	f.start.set(day("2026-11-10"))
	salary := `SELECT count(*) FROM transactions WHERE amount = 4120`
	rent := `SELECT count(*) FROM transactions WHERE amount = -1240`
	first, _, err := f.svc.Import(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV), SkipRows: []int{1},
		SkipRowsSet: true})
	if err != nil || first.Imported != 1 || first.SkippedOld != 1 {
		t.Fatalf("import = %+v %v", first, err)
	}
	f.start.set(day("2026-11-01"))
	again, created, err := f.svc.Import(ctx, A, ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)})
	if err != nil || !created || again.Imported != 2 || again.SkippedOld != 0 {
		t.Fatalf("re-import = %+v %v %v", again, created, err)
	}
	if f.countRows(t, A, rent) != 1 || f.countRows(t, A, salary) != 0 {
		t.Fatal("the excluded row was imported or the old row was not")
	}
}

// Under «never guess», only the person's own rules apply, not the spouse's household rules.
func TestExplicitOnlyOwnRules(t *testing.T) {
	c := candidate{OwnerID: [16]byte{1}, Counterparty: "Anna Muster"}
	spouse := Rule{OwnerID: [16]byte{2}, Field: FieldCounterparty, Op: OpEquals, Value: "Anna Muster",
		CategoryKey: "transfers.people", Status: RuleActive}
	if _, ok := explicitOnly(c, nil, []Rule{spouse}); ok {
		t.Fatal("the spouse's rule applied")
	}
	own := spouse
	own.OwnerID = c.OwnerID
	if d, ok := explicitOnly(c, nil, []Rule{spouse, own}); !ok || d.Category != "transfers.people" {
		t.Fatalf("own rule = %+v %v", d, ok)
	}
}

// The stories run does not set a category on an uncategorised booking of a «never guess»
// counterparty either (§9.66).
func TestStoriesRespectNeverGuess(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.hh.A
	spar := f.kindAccount(t, owner, "Sparkasse", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	f.ingest(t, owner, spar,
		cardTx("2026-11-05", "-76.60", "Osteria Beispiel"),
		p2p("2026-11-06", "38.30", "Anna Schmidt", colleagueIBAN, "Essen Osteria Beispiel"))
	f.setCategory(t, owner, f.find(t, owner, spar.ID, "-76.60").ID, "dining.restaurant")
	half := f.find(t, owner, spar.ID, "38.30")
	f.setTx(t, owner, half.ID, `category_key = NULL, category_source = NULL, needs_review = true`)
	entry, err := f.svc.AddNoAuto(ctx, owner, FieldCounterparty, "Anna Schmidt", "")
	if err != nil {
		t.Fatal(err)
	}
	f.stories(t, owner)
	if cat, _, _ := f.state(t, owner, half.ID); cat != "" {
		t.Fatalf("stories guessed %q for a never-guess counterparty", cat)
	}
	// Without the entry the same run categorises it (the test sees the guard, not a quiet run).
	if err := f.svc.DeleteNoAuto(ctx, owner, entry.ID); err != nil {
		t.Fatal(err)
	}
	f.stories(t, owner)
	if cat, _, _ := f.state(t, owner, half.ID); cat == "" {
		t.Fatal("stories run left the booking alone without the entry: the guard is untested")
	}
}
