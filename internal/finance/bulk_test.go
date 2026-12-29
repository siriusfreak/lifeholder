package finance

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func mustBulk(t *testing.T, f *fixture, s scope.Scope, in BulkInput) BulkEditResult {
	t.Helper()
	r, err := f.svc.BulkEdit(context.Background(), s, in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (f *fixture) taxTags(t *testing.T, s scope.Scope, ids []uuid.UUID) map[uuid.UUID]string {
	t.Helper()
	out := map[uuid.UUID]string{}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT id, COALESCE(tax_tag, '') FROM transactions WHERE id = ANY($1)`, ids)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var tag string
			if err := rows.Scan(&id, &tag); err != nil {
				return err
			}
			out[id] = tag
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Acceptance (§9.57): 30 bookings of a trip get the tax tag in one click; undo restores all 30.
func TestBulkTaxTagAndUndo(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	var raws []RawTransaction
	for i := range 30 {
		raws = append(raws, raw(fmt.Sprintf("2026-10-%02d", i+1), fmt.Sprintf("-%d.50", 10+i), "Hotel Lisboa", fmt.Sprintf("Reise %d", i)))
	}
	f.ingest(t, A, a, raws...)
	trip := f.txs(t, A, TxFilter{AccountID: &a.ID, Limit: 500})
	if len(trip) != 30 {
		t.Fatalf("%d bookings", len(trip))
	}
	ids := make([]uuid.UUID, len(trip))
	for i, x := range trip {
		ids[i] = x.ID
	}
	// One of them already has a tag of its own.
	f.db.MustExec(t, A, `UPDATE transactions SET tax_tag = 'spende', tax_tag_manual = true WHERE id = $1`, ids[0])

	res := mustBulk(t, f, A, BulkInput{IDs: append(ids, ids[3]), Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}})
	if res.Matched != 30 || res.Changed != 30 || res.RunID == uuid.Nil {
		t.Fatalf("run %+v", res)
	}
	for id, tag := range f.taxTags(t, A, ids) {
		if tag != "werbungskosten" {
			t.Fatalf("%s tag %q", id, tag)
		}
	}
	// The same again changes nothing.
	if again := mustBulk(t, f, A, BulkInput{IDs: ids, Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}}); again.Unchanged != 30 {
		t.Fatalf("again %+v", again)
	}
	undo, err := f.svc.UndoBulk(ctx, A, res.RunID)
	if err != nil || undo.Changed != 30 {
		t.Fatalf("undo %+v %v", undo, err)
	}
	tags := f.taxTags(t, A, ids)
	if tags[ids[0]] != "spende" {
		t.Fatalf("own tag not restored: %q", tags[ids[0]])
	}
	for _, id := range ids[1:] {
		if tags[id] != "" {
			t.Fatalf("%s still tagged %q", id, tags[id])
		}
	}
	if _, err := f.svc.UndoBulk(ctx, A, res.RunID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("undo twice: %v", err)
	}
	if _, err := f.svc.UndoBulk(ctx, f.hh.B, res.RunID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse undoes: %v", err)
	}
	runs, err := f.svc.BulkRuns(ctx, A)
	if err != nil || len(runs) != 2 || runs[1].ID != res.RunID || runs[1].UndoneAt == nil || runs[1].Op.TaxTag != TagWerbungskosten {
		t.Fatalf("runs %+v %v", runs, err)
	}
}

// A category by filter; locked, split and the other member's private bookings are skipped; undo
// leaves a booking changed again since.
func TestBulkCategorySkips(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE89370400440532013000", scope.Household)
	private := f.account(t, A, "DE75512108001245126199", scope.Private)
	f.ingest(t, A, joint, raw("2026-09-01", "-60.00", "AMAZON EU", "Monitor"), raw("2026-09-02", "-30.00", "AMAZON EU", "Kabel"),
		raw("2026-09-03", "-30.00", "AMAZON EU", "Maus"), raw("2026-10-04", "-15.00", "AMAZON EU", "Buch"))
	f.ingest(t, A, private, raw("2026-09-05", "-99.00", "AMAZON EU", "Privat"))
	splitTx := f.txs(t, A, TxFilter{AccountID: &joint.ID, Query: "Maus"})[0]
	if _, err := NewSplitService(f.svc, nil).SetTransactionSplit(ctx, A, splitTx.ID, SplitInput{Parts: []SplitPart{
		{Category: "work.equipment", Amount: dd("-20.00"), ItemIndex: -1}, {Category: "shopping.online", Amount: dd("-10.00"), ItemIndex: -1}}}); err != nil {
		t.Fatal(err)
	}
	rs := NewReconcileService(f.svc, nil)
	mustReconcile(t, rs, A, ReconcileInput{AccountID: joint.ID, AsOf: rday("2026-09-01"), Statement: dd("-60")})

	filter := ViewFilter{Counterparty: "amazon", From: ptr(rday("2026-09-01")), To: ptr(rday("2026-09-30"))}
	res := mustBulk(t, f, B, BulkInput{Filter: &filter, Op: BulkOp{Kind: BulkSetCategory, Category: "work.equipment"}})
	// B sees the four joint September bookings, not A's private one.
	if res.Matched != 3 || res.Changed != 1 || res.Locked != 1 || res.Split != 1 {
		t.Fatalf("spouse run %+v", res)
	}
	kabel := f.txs(t, A, TxFilter{AccountID: &joint.ID, Query: "Kabel"})[0]
	if kabel.CategoryKey != "work.equipment" || kabel.CategorySource != SourceUser || kabel.TaxTag != TagWerbungskosten {
		t.Fatalf("kabel %+v", kabel)
	}
	// By ids, A's private booking is the spouse's «forbidden».
	priv := f.find(t, A, private.ID, "-99.00")
	if r := mustBulk(t, f, B, BulkInput{IDs: []uuid.UUID{priv.ID}, Op: BulkOp{Kind: BulkRemoveTaxTag}}); r.Forbidden != 1 || r.Changed != 0 {
		t.Fatalf("private by ids %+v", r)
	}
	// Changed again since: the undo leaves it.
	f.setCategory(t, A, kabel.ID, "shopping.electronics")
	undo, err := f.svc.UndoBulk(ctx, B, res.RunID)
	if err != nil || undo.Changed != 0 || undo.Forbidden != 1 {
		t.Fatalf("undo %+v %v", undo, err)
	}
	if k := f.txs(t, A, TxFilter{AccountID: &joint.ID, Query: "Kabel"})[0]; k.CategoryKey != "shopping.electronics" {
		t.Fatalf("undo overwrote %q", k.CategoryKey)
	}

	for _, in := range []BulkInput{
		{Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagSpende}},
		{IDs: []uuid.UUID{kabel.ID}, Op: BulkOp{Kind: BulkSetCategory, Category: "nope"}},
		{IDs: []uuid.UUID{kabel.ID}, Op: BulkOp{Kind: "delete"}},
		{IDs: manyIDs(maxBulk + 1), Op: BulkOp{Kind: BulkRemoveTaxTag}},
	} {
		if _, err := f.svc.BulkEdit(ctx, A, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in.Op, err)
		}
	}
}

// Acceptance (§9.57): the view «Amazon > 50 €, 2026, no receipt» saves, reloads and exports a CSV
// whose sum matches.
func TestSavedViewSearchAndExport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	a := f.account(t, A, "DE89370400440532013000", scope.Household)
	f.ingest(t, A, a,
		raw("2026-02-01", "-120.00", "AMAZON EU S.A R.L.", "Bestellung 1"),
		raw("2026-03-01", "-75.50", "Amazon Marketplace", "Bestellung 2"),
		raw("2026-03-02", "-49.99", "AMAZON EU S.A R.L.", "zu klein"),
		raw("2025-12-30", "-300.00", "AMAZON EU S.A R.L.", "letztes Jahr"),
		raw("2026-04-01", "80.00", "AMAZON EU S.A R.L.", "Erstattung"),
		raw("2026-04-02", "-60.00", "REWE", "kein Amazon"))
	withReceipt := f.txs(t, A, TxFilter{Query: "Bestellung 1"})[0]
	f.db.MustExec(t, A, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
		VALUES ($1, $2, 'private', 'document', gen_random_uuid(), 'transaction', $3, 'payment')`, A.UserID, A.HouseholdID, withReceipt.ID)

	filter := map[string]any{"counterparty": "amazon", "direction": "out", "amount_min": "50", "from": "2026-01-01",
		"to": "2026-12-31", "has_receipt": false}
	v, err := f.svc.CreateView(ctx, A, ViewBookings, "Amazon > 50 €, 2026, ohne Beleg", filter, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Visibility != scope.Private || !v.Pinned || !v.IsMine {
		t.Fatalf("view %+v", v)
	}
	if _, err := f.svc.CreateView(ctx, A, ViewBookings, v.Name, filter, false, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := f.svc.CreateView(ctx, A, ViewBookings, "bad", map[string]any{"colour": "red"}, false, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown key: %v", err)
	}
	// Reload: private, so only A sees it; pinned shows on A's overview.
	if vs, _ := f.svc.ListViews(ctx, B, "", false); len(vs) != 0 {
		t.Fatalf("spouse sees %+v", vs)
	}
	pinned, err := f.svc.ListViews(ctx, A, ViewBookings, true)
	if err != nil || len(pinned) != 1 || pinned[0].ID != v.ID {
		t.Fatalf("pinned %+v %v", pinned, err)
	}
	b, _ := mustJSONToFilter(t, pinned[0].Filter)
	page, totals, err := f.svc.SearchTransactions(ctx, A, b, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if totals.Count != 1 || !totals.Sum.Equal(dd("-75.50")) || len(page.Items) != 1 || page.Items[0].Counterparty != "Amazon Marketplace" {
		t.Fatalf("search %+v %+v", totals, page.Items)
	}
	// Without the receipt condition: two bookings, paged one by one.
	b.HasReceipt = nil
	page, totals, err = f.svc.SearchTransactions(ctx, A, b, "", 1)
	if err != nil || totals.Count != 2 || !totals.Sum.Equal(dd("-195.50")) || page.NextCursor == "" {
		t.Fatalf("search2 %+v %v", totals, err)
	}
	next, _, err := f.svc.SearchTransactions(ctx, A, b, page.NextCursor, 1)
	if err != nil || len(next.Items) != 1 || next.Items[0].ID == page.Items[0].ID || next.NextCursor != "" {
		t.Fatalf("page 2 %+v %v", next, err)
	}

	var buf bytes.Buffer
	exp, err := f.svc.ExportTransactions(ctx, A, b, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(buf.String(), "\ufeff") {
		t.Fatal("no BOM")
	}
	r := csv.NewReader(strings.NewReader(strings.TrimPrefix(buf.String(), "\ufeff")))
	r.Comma = ';'
	rows, err := r.ReadAll()
	if err != nil || len(rows) != 3 || rows[0][0] != "Дата" {
		t.Fatalf("csv %v %v", rows, err)
	}
	sum := decimal.Zero
	for _, row := range rows[1:] {
		sum = sum.Add(decimal.RequireFromString(strings.Replace(row[7], ",", ".", 1)))
	}
	if !sum.Equal(exp.Sum) || !sum.Equal(dd("-195.50")) {
		t.Fatalf("csv sum %s, totals %s", sum, exp.Sum)
	}

	// Share, rename, unpin; the spouse sees it, may not change it; the owner deletes it.
	hh := scope.Household
	v, err = f.svc.UpdateView(ctx, A, v.ID, SavedViewPatch{Name: ptr("Amazon 2026"), Pinned: ptr(false), Visibility: &hh})
	if err != nil || v.Name != "Amazon 2026" || v.Pinned || v.Visibility != scope.Household {
		t.Fatalf("update %+v %v", v, err)
	}
	if vs, _ := f.svc.ListViews(ctx, B, ViewBookings, false); len(vs) != 1 || vs[0].IsMine {
		t.Fatalf("spouse list %+v", vs)
	}
	if _, err := f.svc.UpdateView(ctx, B, v.ID, SavedViewPatch{Name: ptr("x")}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse update: %v", err)
	}
	if err := f.svc.DeleteView(ctx, B, v.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse delete: %v", err)
	}
	if err := f.svc.DeleteView(ctx, A, v.ID); err != nil {
		t.Fatal(err)
	}

	// Documents views keep the documents list's parameters only.
	dv, err := f.svc.CreateView(ctx, A, ViewDocuments, "Rechnungen 2026", map[string]any{"type": "invoice", "from": "2026-01-01",
		"current_only": true, "q": ""}, false, "")
	if err != nil || dv.Filter["type"] != "invoice" || dv.Filter["current_only"] != true || dv.Filter["q"] != nil {
		t.Fatalf("documents view %+v %v", dv, err)
	}
	if _, err := f.svc.CreateView(ctx, A, ViewDocuments, "x", map[string]any{"q": "<script>"}, false, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("documents view value: %v", err)
	}
}

func mustJSONToFilter(t *testing.T, m map[string]any) (ViewFilter, error) {
	t.Helper()
	clean, err := cleanViewFilter(ViewBookings, m)
	if err != nil {
		t.Fatal(err)
	}
	f, err := viewFilterFromMap(clean)
	if err != nil {
		t.Fatal(err)
	}
	return f, nil
}

func TestViewFilterValidation(t *testing.T) {
	bad := []map[string]any{
		{"category": "nope"}, {"tax_tag": "x"}, {"direction": "up"}, {"amount_min": "-1"}, {"amount_min": "5", "amount_max": "1"},
		{"from": "2026-02-01", "to": "2026-01-01"}, {"iban": "123"}, {"scope": "nobody"},
	}
	for _, m := range bad {
		if _, err := cleanViewFilter(ViewBookings, m); !errors.Is(err, ErrInvalid) {
			t.Errorf("%v: %v", m, err)
		}
	}
	if _, err := cleanViewFilter(ViewBookings, map[string]any{"tax_tag": "none", "iban": "DE89 3704 0044 0532 0130 00"}); err != nil {
		t.Errorf("valid: %v", err)
	}
	if got := csvSafe("=SUM(A1)"); got != "'=SUM(A1)" {
		t.Errorf("csvSafe %q", got)
	}
	if got := exportFilename("Amazon > 50 €, 2026", t0); got != "lifeholder-Amazon-50-2026-20261120.csv" {
		t.Errorf("filename %q", got)
	}
}

func manyIDs(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}
