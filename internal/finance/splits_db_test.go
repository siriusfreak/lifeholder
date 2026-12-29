package finance

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func decp(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func dd(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// splitFixture: a dm purchase of 30.00 on the shared account, matched to A's private mail receipt
// with three lines (shampoo, printer paper, chocolate = 27.50) and a 2.50 remainder.
type splitFixture struct {
	*fixture
	joint   Account
	tx      Transaction
	receipt mailport.Payable
	splits  *SplitService
}

func newSplitFixture(t *testing.T) splitFixture {
	t.Helper()
	f := newFixture(t)
	A := f.hh.A
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-11-10", "-30.00", "DM DROGERIE MARKT", "dm-drogerie markt sagt danke"))
	src := &fakePayables{}
	p := payable(A, "receipt", "dm-drogerie markt", "30.00", "2026-11-10")
	p.Items = []mailport.PayableItem{{Desc: "Balea Shampoo 300ml", Amount: decp("3.45")},
		{Desc: "Druckerpapier A4 500 Blatt", Amount: decp("19.95")}, {Desc: "Ritter Sport Schokolade", Amount: decp("4.10")}}
	rc := src.add(p)
	rcpt := f.receipts(src, &fakeTasks{})
	if n := mustMatch(t, rcpt, A); n != 1 {
		t.Fatalf("matched %d", n)
	}
	tx := f.find(t, A, joint.ID, "-30.00")
	f.setCategory(t, A, tx.ID, "groceries.drugstore")
	tx = f.find(t, A, joint.ID, "-30.00")
	return splitFixture{fixture: f, joint: joint, tx: tx, receipt: rc, splits: NewSplitService(f.svc, rcpt)}
}

func (sf splitFixture) suggestion(t *testing.T, s scope.Scope) SplitSuggestion {
	t.Helper()
	ts, err := sf.splits.TransactionSplit(context.Background(), s, sf.tx.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts.Suggestions) != 1 {
		t.Fatalf("suggestions = %+v", ts.Suggestions)
	}
	return ts.Suggestions[0]
}

func (sf splitFixture) split(t *testing.T, s scope.Scope, in SplitInput) TxSplit {
	t.Helper()
	ts, err := sf.splits.SetTransactionSplit(context.Background(), s, sf.tx.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestSplitFromPrivateReceipt(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A, B := sf.hh.A, sf.hh.B

	sg := sf.suggestion(t, A)
	if sg.Source != SplitMail || sg.SourceID != sf.receipt.ID || !sg.Mine || len(sg.Parts) != 4 || sg.Exceeds {
		t.Fatalf("suggestion = %+v", sg)
	}
	wantCats := []string{"groceries.drugstore", "work.equipment", "groceries.supermarket", "groceries.drugstore"}
	for i, p := range sg.Parts {
		if p.Category != wantCats[i] {
			t.Errorf("part %d category %s, want %s", i, p.Category, wantCats[i])
		}
	}
	if !sg.Parts[3].Remainder || !sg.Parts[3].Amount.Equal(dd("-2.50")) || sg.Parts[1].TaxTag != TagWerbungskosten {
		t.Fatalf("remainder/tag: %+v", sg.Parts)
	}
	// The spouse sees the shared booking, but not A's private receipt: no suggestion.
	if ts, err := sf.splits.TransactionSplit(ctx, B, sf.tx.ID); err != nil || len(ts.Suggestions) != 0 || !ts.CanEdit {
		t.Fatalf("spouse: %+v %v", ts, err)
	}

	ts := sf.split(t, A, SplitInput{Parts: sg.Parts, Source: SplitMail, SourceID: sf.receipt.ID})
	if len(ts.Parts) != 4 || !ts.ByMe || !ts.LabelsMine || ts.LabelsShared || ts.Parts[1].Label != "Druckerpapier A4 500 Blatt" ||
		ts.PrevCategory != "groceries.drugstore" {
		t.Fatalf("split = %+v", ts)
	}
	tx := sf.find(t, A, sf.joint.ID, "-30.00")
	if tx.CategorySource != SourceSplit || tx.CategoryKey != "work.equipment" || tx.TaxTag != "" {
		t.Fatalf("booking = %s/%s/%s", tx.CategoryKey, tx.CategorySource, tx.TaxTag)
	}

	// The spouse: the categories and amounts, never the item names or the receipt.
	tsB, err := sf.splits.TransactionSplit(ctx, B, sf.tx.ID)
	if err != nil || len(tsB.Parts) != 4 || !tsB.LabelsHidden || tsB.LabelsMine {
		t.Fatalf("spouse split = %+v %v", tsB, err)
	}
	for _, p := range tsB.Parts {
		if p.Label != "" || p.SourceID != uuid.Nil || p.Source != "" {
			t.Fatalf("spouse sees an item name: %+v", p)
		}
	}
	if n := sf.countRows(t, B, `SELECT count(*) FROM finance_tx_split_labels`); n != 0 {
		t.Fatalf("spouse sees %d labels", n)
	}
	outB, err := TaxReader{db: sf.db}.Outflows(ctx, B, port.OutflowFilter{IDs: []uuid.UUID{sf.tx.ID}})
	if err != nil || len(outB) != 1 || len(outB[0].Parts) != 4 || outB[0].Parts[1].Label != "" {
		t.Fatalf("spouse outflows: %+v %v", outB, err)
	}

	// Sharing the names shows them; taking them back hides them again.
	if ts, err = sf.splits.ShareSplitLabels(ctx, A, sf.tx.ID, true); err != nil || !ts.LabelsShared {
		t.Fatalf("share: %+v %v", ts, err)
	}
	if tsB, _ = sf.splits.TransactionSplit(ctx, B, sf.tx.ID); tsB.Parts[0].Label != "Balea Shampoo 300ml" || tsB.LabelsHidden ||
		tsB.Parts[0].SourceID != sf.receipt.ID {
		t.Fatalf("shared names: %+v", tsB)
	}
	if _, err = sf.splits.ShareSplitLabels(ctx, A, sf.tx.ID, false); err != nil {
		t.Fatal(err)
	}
	if tsB, _ = sf.splits.TransactionSplit(ctx, B, sf.tx.ID); tsB.Parts[0].Label != "" || !tsB.LabelsHidden {
		t.Fatalf("names taken back: %+v", tsB)
	}
}

func TestSplitTotalsCountOnce(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A, B := sf.hh.A, sf.hh.B
	before := sf.periodSummary(t, A, "2026-11-01", "2026-11-30")
	sg := sf.suggestion(t, A)
	sg.Parts[2].PersonID = B.UserID // the chocolate was B's
	sf.split(t, A, SplitInput{Parts: sg.Parts, Source: SplitMail, SourceID: sf.receipt.ID})

	for _, s := range []scope.Scope{A, B} {
		sum := sf.periodSummary(t, s, "2026-11-01", "2026-11-30")
		if !sum.Expenses.Equal(before.Expenses) || sum.Transactions != before.Transactions {
			t.Fatalf("totals changed: %s/%d → %s/%d", before.Expenses, before.Transactions, sum.Expenses, sum.Transactions)
		}
		if got := categorySum(sum, "groceries"); !got.Equal(dd("-10.05")) {
			t.Fatalf("groceries = %s", got)
		}
		if got := categorySum(sum, "work"); !got.Equal(dd("-19.95")) {
			t.Fatalf("work = %s", got)
		}
		if sum.TaxRelevant != 1 {
			t.Fatalf("tax relevant = %d", sum.TaxRelevant)
		}
	}
	// «Mine»: the part named for B is B's; the rest of A's booking is A's.
	mineA, err := sf.svc.Summary(ctx, A, ListMine, day("2026-11-01"), day("2026-11-30"), SummaryFilter{})
	if err != nil || !mineA.Expenses.Equal(dd("-25.90")) {
		t.Fatalf("A mine = %s %v", mineA.Expenses, err)
	}
	mineB, err := sf.svc.Summary(ctx, B, ListMine, day("2026-11-01"), day("2026-11-30"), SummaryFilter{})
	if err != nil || !mineB.Expenses.Equal(dd("-4.10")) {
		t.Fatalf("B mine = %s %v", mineB.Expenses, err)
	}
	// A category filter finds the booking by a part and sums the part only.
	work, err := sf.svc.Summary(ctx, A, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{Category: "work"})
	if err != nil || !work.Expenses.Equal(dd("-19.95")) || work.Transactions != 1 {
		t.Fatalf("work filter = %+v %v", work, err)
	}
	if l := sf.txs(t, A, TxFilter{Category: "groceries.supermarket"}); len(l) != 1 {
		t.Fatalf("list by a part's category: %d", len(l))
	}
	if l := sf.txs(t, B, TxFilter{TaxTag: TagWerbungskosten}); len(l) != 1 {
		t.Fatalf("list by a part's tag: %d", len(l))
	}
	totals, err := TaxReader{db: sf.db}.Totals(ctx, A, 2026, []string{"work"})
	if err != nil || len(totals) != 1 || !totals[0].Amount.Equal(dd("-19.95")) {
		t.Fatalf("tax totals = %+v %v", totals, err)
	}
	rel, err := TaxReader{db: sf.db}.ListTaxRelevant(ctx, A, 2026)
	if err != nil || len(rel) != 1 || !rel[0].Amount.Equal(dd("-19.95")) || rel[0].TaxTag != string(TagWerbungskosten) {
		t.Fatalf("tax relevant = %+v %v", rel, err)
	}
}

func TestSplitRulesUndoAndCorrection(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A, B := sf.hh.A, sf.hh.B
	sg := sf.suggestion(t, A)
	sf.split(t, A, SplitInput{Parts: sg.Parts})

	// A rule for dm applied to existing bookings leaves the split alone.
	r, n, err := sf.svc.CreateRuleWith(ctx, A, Rule{Field: FieldCounterparty, Op: OpContains, Value: "DM DROGERIE",
		CategoryKey: "groceries.supermarket", Visibility: scope.Household, Status: RuleActive}, true)
	if err != nil || n != 0 {
		t.Fatalf("rule %v applied to %d", err, n)
	}
	if _, err := sf.svc.ApplyRule(ctx, A, r.ID); err != nil {
		t.Fatal(err)
	}
	if tx := sf.find(t, A, sf.joint.ID, "-30.00"); tx.CategorySource != SourceSplit || tx.CategoryKey != "work.equipment" {
		t.Fatalf("rule overrode the split: %s/%s", tx.CategoryKey, tx.CategorySource)
	}

	// Undo by the spouse (a shared booking is co-owned): the category before the split comes back.
	ts, err := sf.splits.DeleteTransactionSplit(ctx, B, sf.tx.ID)
	if err != nil || len(ts.Parts) != 0 {
		t.Fatalf("undo: %+v %v", ts, err)
	}
	tx := sf.find(t, A, sf.joint.ID, "-30.00")
	if tx.CategorySource != SourceUser || tx.CategoryKey != "groceries.drugstore" {
		t.Fatalf("after undo: %s/%s", tx.CategoryKey, tx.CategorySource)
	}
	if n := sf.countRows(t, A, `SELECT count(*) FROM finance_tx_split_labels`); n != 0 {
		t.Fatalf("%d labels left", n)
	}

	// Split again by the spouse (no receipt for them: by hand), then one category by hand replaces it.
	parts := []SplitPart{{Category: "groceries.drugstore", Amount: dd("-20"), ItemIndex: -1, Label: "Windeln"},
		{Category: "health.pharmacy", Amount: dd("-10"), ItemIndex: -1}}
	if _, err := sf.splits.SetTransactionSplit(ctx, B, sf.tx.ID, SplitInput{Parts: parts}); err != nil {
		t.Fatal(err)
	}
	if ts, _ := sf.splits.TransactionSplit(ctx, A, sf.tx.ID); len(ts.Parts) != 2 || !ts.LabelsHidden || ts.ByMe {
		t.Fatalf("owner sees the spouse's split: %+v", ts)
	}
	sf.setCategory(t, A, sf.tx.ID, "shopping.other")
	if n := sf.countRows(t, B, `SELECT count(*) FROM finance_tx_split_parts`); n != 0 {
		t.Fatalf("%d parts survive a category by hand", n)
	}
	if n := sf.countRows(t, B, `SELECT count(*) FROM finance_tx_split_labels`); n != 0 {
		t.Fatalf("%d of the spouse's names survive", n)
	}
}

func TestSplitValidationAndAccess(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A, B := sf.hh.A, sf.hh.B
	good := []SplitPart{{Category: "groceries", Amount: dd("-12.50"), ItemIndex: -1},
		{Category: "work.equipment", Amount: dd("-17.50"), ItemIndex: -1}}
	cases := map[string]SplitInput{
		"sum":      {Parts: []SplitPart{good[0], {Category: "work", Amount: dd("-17"), ItemIndex: -1}}},
		"one part": {Parts: good[:1]},
		"transfer": {Parts: []SplitPart{good[0], {Category: "transfers.internal", Amount: dd("-17.50"), ItemIndex: -1}}},
		"unknown":  {Parts: []SplitPart{good[0], {Category: "nope", Amount: dd("-17.50"), ItemIndex: -1}}},
		"cents":    {Parts: []SplitPart{{Category: "groceries", Amount: dd("-12.505"), ItemIndex: -1}, {Category: "work", Amount: dd("-17.495"), ItemIndex: -1}}},
		"stranger": {Parts: []SplitPart{good[0], {Category: "work", Amount: dd("-17.50"), ItemIndex: -1, PersonID: uuid.New()}}},
	}
	for name, in := range cases {
		if _, err := sf.splits.SetTransactionSplit(ctx, A, sf.tx.ID, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A receipt the caller does not see linked: no error, but the names keep no provenance.
	if ts, err := sf.splits.SetTransactionSplit(ctx, A, sf.tx.ID, SplitInput{Parts: []SplitPart{
		{Category: "groceries", Amount: dd("-12.50"), ItemIndex: 0, Label: "Brot"},
		{Category: "work", Amount: dd("-17.50"), ItemIndex: 1, Label: "Papier"}}, Source: SplitMail, SourceID: uuid.New()}); err != nil ||
		ts.Parts[0].Source != SplitManual || ts.Parts[0].SourceID != uuid.Nil || ts.Parts[0].ItemIndex != -1 {
		t.Fatalf("foreign receipt: %+v %v", ts, err)
	}
	if _, err := sf.splits.DeleteTransactionSplit(ctx, A, sf.tx.ID); err != nil {
		t.Fatal(err)
	}
	// B's private card booking: A neither sees nor splits it.
	card := sf.account(t, B, "DE89370400440532013000", scope.Private)
	sf.ingest(t, B, card, raw("2026-11-11", "-40.00", "IKEA", ""))
	ikea := sf.find(t, B, card.ID, "-40.00")
	if _, err := sf.splits.SetTransactionSplit(ctx, A, ikea.ID, SplitInput{Parts: []SplitPart{
		{Category: "shopping.home", Amount: dd("-20"), ItemIndex: -1}, {Category: "groceries", Amount: dd("-20"), ItemIndex: -1}}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("A split B's private booking: %v", err)
	}
	// A credit cannot be split.
	sf.ingest(t, A, sf.joint, raw("2026-11-12", "15.00", "ERSTATTUNG", ""))
	credit := sf.find(t, A, sf.joint.ID, "15.00")
	if _, err := sf.splits.SetTransactionSplit(ctx, A, credit.ID, SplitInput{Parts: []SplitPart{
		{Category: "groceries", Amount: dd("10"), ItemIndex: -1}, {Category: "work", Amount: dd("5"), ItemIndex: -1}}}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("credit split: %v", err)
	}

	// Unsharing the account makes the split private with it: B loses the parts with the booking.
	sf.split(t, A, SplitInput{Parts: good, ShareLabels: true})
	priv := scope.Private
	if _, err := sf.svc.UpdateAccount(ctx, A, sf.joint.ID, AccountPatch{Visibility: &priv}); err != nil {
		t.Fatal(err)
	}
	if n := sf.countRows(t, B, `SELECT count(*) FROM finance_tx_split_parts`); n != 0 {
		t.Fatalf("spouse still sees %d parts", n)
	}
	if n := sf.countRows(t, A, `SELECT count(*) FROM finance_tx_split_parts WHERE visibility = 'private'`); n != 2 {
		t.Fatalf("owner's parts: %d private", n)
	}
}

func TestSplitIsolation(t *testing.T) {
	sf := newSplitFixture(t)
	A, B := sf.hh.A, sf.hh.B
	card := sf.account(t, A, "DE89370400440532013000", scope.Private)
	sf.ingest(t, A, card, raw("2026-11-11", "-40.00", "IKEA", ""))
	ikea := sf.find(t, A, card.ID, "-40.00")
	if _, err := sf.splits.SetTransactionSplit(context.Background(), A, ikea.ID, SplitInput{Parts: []SplitPart{
		{Category: "shopping.home", Amount: dd("-25"), ItemIndex: -1, Label: "Regal"},
		{Category: "groceries", Amount: dd("-15"), ItemIndex: -1, Label: "Köttbullar"}}}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT count(*) FROM finance_tx_splits`, `SELECT count(*) FROM finance_tx_split_parts`,
		`SELECT count(*) FROM finance_tx_split_labels`} {
		if n := sf.countRows(t, B, q); n != 0 {
			t.Fatalf("%s: spouse sees %d", q, n)
		}
		if n := sf.countRows(t, A, q); n == 0 {
			t.Fatalf("%s: owner sees none", q)
		}
	}
	// B cannot write a part into A's private booking's split, whoever B names as its owner.
	var head uuid.UUID
	if err := sf.db.InScope(context.Background(), A, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT id FROM finance_tx_splits WHERE tx_id = $1`, ikea.ID).Scan(&head)
	}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		owner uuid.UUID
		vis   string
	}{{A.UserID, "private"}, {A.UserID, "household"}, {B.UserID, "household"}, {B.UserID, "private"}} {
		err := sf.db.InScope(context.Background(), B, func(tx pgx.Tx) error {
			_, err := tx.Exec(context.Background(), `INSERT INTO finance_tx_split_parts (owner_id, household_id, visibility, split_id,
				tx_id, position, category_key, amount) VALUES ($1, $2, $3, $4, $5, 9, 'groceries', -1)`,
				c.owner, B.HouseholdID, c.vis, head, ikea.ID)
			return err
		})
		var pe *pgconn.PgError
		if !errors.As(err, &pe) || pe.Code != "42501" {
			t.Fatalf("B inserted a part (%s, %s): %v", c.owner, c.vis, err)
		}
	}
	// A part never moves to another booking.
	err := sf.db.InScope(context.Background(), A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE finance_tx_split_parts SET tx_id = $1 WHERE tx_id = $2`, sf.tx.ID, ikea.ID)
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23514" {
		t.Fatalf("moved a part: %v", err)
	}
}

// Review fix: a manual category replaces the split even when the booking's source no longer says
// split (a reverted action or the pairing changed it), and reverting an action drops a later split.
func TestSplitDroppedWhateverTheSource(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A := sf.hh.A
	sg := sf.suggestion(t, A)
	sf.split(t, A, SplitInput{Parts: sg.Parts, Source: SplitMail, SourceID: sf.receipt.ID})
	if err := sf.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET category_source = 'llm' WHERE id = $1`, sf.tx.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sf.setCategory(t, A, sf.tx.ID, "shopping.other")
	if n := sf.countRows(t, A, `SELECT count(*) FROM finance_tx_split_parts`); n != 0 {
		t.Fatalf("%d parts survive a category by hand", n)
	}
	sum := sf.periodSummary(t, A, "2026-11-01", "2026-11-30")
	if got := categorySum(sum, "shopping"); !got.Equal(dd("-30")) {
		t.Fatalf("shopping = %s", got)
	}

	// An action set a category, then the booking was split: reverting the action drops the split.
	act := SetCategoryAction{svc: sf.svc}
	proposal := uuid.New()
	params, _ := json.Marshal(SetCategoryParams{TransactionID: sf.tx.ID, Category: "groceries.drugstore"})
	var result json.RawMessage
	if err := sf.db.InScope(ctx, A, func(tx pgx.Tx) error {
		var err error
		result, err = act.Execute(ctx, actions.Run{ProposalID: proposal, Scope: A, Params: params, Tx: tx})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sf.split(t, A, SplitInput{Parts: sg.Parts, Source: SplitMail, SourceID: sf.receipt.ID})
	if err := sf.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return act.Revert(ctx, actions.Run{ProposalID: proposal, Scope: A, Tx: tx}, result)
	}); err != nil {
		t.Fatal(err)
	}
	if n := sf.countRows(t, A, `SELECT count(*) FROM finance_tx_split_parts`); n != 0 {
		t.Fatalf("%d parts survive the revert", n)
	}
	if tx := sf.find(t, A, sf.joint.ID, "-30.00"); tx.CategoryKey != "shopping.other" || tx.CategorySource == SourceSplit {
		t.Fatalf("after revert: %s/%s", tx.CategoryKey, tx.CategorySource)
	}
}

// Review fix: the spouse re-saves (and restores after an undo) a split whose shared names came
// from the owner's private mail receipt.
func TestSplitSpouseResavesSharedReceiptNames(t *testing.T) {
	sf := newSplitFixture(t)
	ctx := context.Background()
	A, B := sf.hh.A, sf.hh.B
	sg := sf.suggestion(t, A)
	sf.split(t, A, SplitInput{Parts: sg.Parts, Source: SplitMail, SourceID: sf.receipt.ID, ShareLabels: true})
	seen, err := sf.splits.TransactionSplit(ctx, B, sf.tx.ID)
	if err != nil || seen.Parts[0].Label == "" {
		t.Fatalf("spouse view: %+v %v", seen, err)
	}
	again := SplitInput{Parts: seen.Parts, Source: SplitMail, SourceID: seen.Parts[0].SourceID, ShareLabels: true}
	ts, err := sf.splits.SetTransactionSplit(ctx, B, sf.tx.ID, again)
	if err != nil {
		t.Fatalf("spouse re-save: %v", err)
	}
	// Provenance kept (the split it replaced carried it), and the owner still sees the names.
	if ts.Parts[1].SourceID != sf.receipt.ID || ts.Parts[1].ItemIndex != 1 {
		t.Fatalf("provenance: %+v", ts.Parts[1])
	}
	if tsA, _ := sf.splits.TransactionSplit(ctx, A, sf.tx.ID); tsA.Parts[1].Label != "Druckerpapier A4 500 Blatt" || tsA.LabelsHidden {
		t.Fatalf("owner after the spouse's re-save: %+v", tsA)
	}
	// Undo, then restore what was there: the names come back as the spouse's own, without the receipt.
	if _, err := sf.splits.DeleteTransactionSplit(ctx, B, sf.tx.ID); err != nil {
		t.Fatal(err)
	}
	ts, err = sf.splits.SetTransactionSplit(ctx, B, sf.tx.ID, again)
	if err != nil {
		t.Fatalf("spouse restore: %v", err)
	}
	if len(ts.Parts) != 4 || ts.Parts[1].Label != "Druckerpapier A4 500 Blatt" || ts.Parts[1].SourceID != uuid.Nil {
		t.Fatalf("restored: %+v", ts.Parts)
	}
	if n := sf.countRows(t, A, `SELECT count(*) FROM finance_tx_split_parts`); n != 4 {
		t.Fatalf("owner sees %d parts", n)
	}
}
