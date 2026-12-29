package finance

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// markInReview puts bookings into the review queue as the pipeline does when it has no confident
// answer, with its guess.
func (f *fixture) markInReview(t *testing.T, s scope.Scope, guess string, ids ...uuid.UUID) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		for _, id := range ids {
			if err := markReview(context.Background(), tx, id, decision{Category: guess, Confidence: 0.42, Model: "test"}, t0); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// uncatAll pages query_transactions uncategorized through to the end.
func uncatAll(t *testing.T, svc *Service, s scope.Scope, in QueryTransactionsInput) ([]ToolTransaction, int) {
	t.Helper()
	in.Uncategorized = true
	var all []ToolTransaction
	total := -1
	for range 20 {
		out, err := queryForAgent(context.Background(), svc, s, in)
		if err != nil {
			t.Fatal(err)
		}
		if out.Total == nil {
			t.Fatal("uncategorized answer without total")
		}
		total = *out.Total
		all = append(all, out.Transactions...)
		if out.NextCursor == "" {
			if out.More {
				t.Fatal("more without next_cursor")
			}
			return all, total
		}
		in.Cursor = out.NextCursor
	}
	t.Fatal("paging did not end")
	return nil, 0
}

func refIDs(txs []ToolTransaction) []uuid.UUID {
	out := make([]uuid.UUID, len(txs))
	for i, x := range txs {
		k, _ := refs.ParseKey(x.Ref)
		out[i] = k.ID
	}
	return sortedIDs(out)
}

func sortedIDs(ids []uuid.UUID) []uuid.UUID {
	out := slices.Clone(ids)
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out
}

func groupIDs(t *testing.T, gs []ReviewCategoryGroup) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	for _, g := range gs {
		for _, raw := range g.IDs {
			out = append(out, uuid.MustParse(raw))
		}
	}
	return sortedIDs(out)
}

func TestUncategorizedForAgents(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.share(t, a, f.account(t, a, "DE02120300000000202051", scope.Private), scope.Household)
	privA := f.account(t, a, "DE89370400440532013000", scope.Private)
	privB := f.account(t, b, "DE75512108001245126199", scope.Private)
	f.ingest(t, a, joint, raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"),
		raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"),
		raw("2026-11-05", "-20.00", "", "Purchase at Beispielsoft"),
		raw("2026-11-06", "-25.00", "", "Purchase at Beispielsoft"),
		raw("2026-11-07", "-12.00", "Kino am Markt", "Ticket"))
	f.ingest(t, a, privA, raw("2026-11-04", "-9.99", "Netflix", "Abo"))
	f.ingest(t, b, privB, raw("2026-11-02", "-7.50", "Bäckerei", "Brot"))
	all := f.txs(t, a, TxFilter{Scope: ListAll})
	id := func(cp, purpose string) uuid.UUID {
		t.Helper()
		for _, x := range all {
			if x.Counterparty == cp && x.Purpose == purpose {
				return x.ID
			}
		}
		t.Fatalf("no booking %q %q", cp, purpose)
		return uuid.Nil
	}
	rewe, gift, netflix := id("REWE Markt", "Einkauf"), id("Juwelier Schmidt", "Ring"), id("Netflix", "Abo")
	var shopRows []uuid.UUID
	for _, x := range all {
		if x.Purpose == "Purchase at Beispielsoft" {
			shopRows = append(shopRows, x.ID)
		}
	}
	bakery := f.txs(t, b, TxFilter{Scope: ListMine})[0].ID
	f.markInReview(t, a, "shopping", rewe, gift, netflix)
	f.markInReview(t, a, "", shopRows...)
	f.markInReview(t, b, "food.bakery", bakery)
	// Kino stays uncategorised but out of the review queue: «Без категории» does not count it.
	if _, err := f.svc.SetTransactionHidden(ctx, a, gift, true); err != nil {
		t.Fatal(err)
	}

	wantA := sortedIDs(append([]uuid.UUID{rewe, gift, netflix}, shopRows...))
	// The spouse sees the shared bookings, not the hidden one nor the owner's private account, and her own.
	wantB := sortedIDs(append([]uuid.UUID{rewe, bakery}, shopRows...))
	for _, c := range []struct {
		name string
		s    scope.Scope
		want []uuid.UUID
	}{{"owner", a, wantA}, {"spouse", b, wantB}} {
		got, total := uncatAll(t, f.svc, c.s, QueryTransactionsInput{Limit: 2})
		if ids := refIDs(got); !slices.Equal(ids, c.want) || total != len(c.want) {
			t.Fatalf("%s: uncategorized = %v (total %d), want %v", c.name, ids, total, c.want)
		}
		// The same bookings the app's «Без категории» counts and lists.
		sum, err := f.svc.Summary(ctx, c.s, ListAll, t0.AddDate(-1, 0, 0), t0, SummaryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		if sum.Review != int64(len(c.want)) {
			t.Errorf("%s: app counts %d, the tool %d", c.name, sum.Review, len(c.want))
		}
		var tab []uuid.UUID
		for _, x := range f.txs(t, c.s, TxFilter{Scope: ListAll, Review: true}) {
			tab = append(tab, x.ID)
		}
		if !slices.Equal(sortedIDs(tab), c.want) {
			t.Errorf("%s: the tab lists %v", c.name, tab)
		}
		for _, x := range got {
			k, _ := refs.ParseKey(x.Ref)
			switch k.ID {
			case gift:
				if !x.HiddenFromSpouse || !x.InReview || x.SuggestedCategory != "shopping" || x.Confidence == nil || *x.Confidence != 0.42 {
					t.Errorf("hidden booking = %+v", x)
				}
			case rewe:
				if x.HiddenFromSpouse || !x.Shared || x.Mine != (c.s == a) || x.Account == "" || x.Counterparty != "REWE Markt" {
					t.Errorf("%s: shared booking = %+v", c.name, x)
				}
			}
		}
		// Plan by filter targets the same bookings, and narrows like any filter.
		v, err := PlanFilter{Uncategorized: true}.view()
		if err != nil {
			t.Fatal(err)
		}
		var planned []uuid.UUID
		if err := f.db.InScope(ctx, c.s, func(tx pgx.Tx) error {
			planned, err = viewIDs(ctx, tx, v, maxBulk)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(sortedIDs(planned), c.want) {
			t.Errorf("%s: plan filter = %v, want %v", c.name, planned, c.want)
		}
		// finance_review's groups reach every one of them.
		m := &Module{svc: f.svc}
		rev, err := m.Review(ctx, c.s, "categories", ReceiptQuery{})
		if err != nil {
			t.Fatal(err)
		}
		if ids := groupIDs(t, rev.Uncategorized); !slices.Equal(ids, c.want) || rev.UncategorizedTotal != len(c.want) ||
			rev.UncategorizedTruncated || rev.UncategorizedGroupsTotal != len(rev.Uncategorized) {
			t.Errorf("%s: review groups = %+v", c.name, rev)
		}
		if rev.EmptyCounterparty[string(AccountFile)] != len(shopRows) {
			t.Errorf("%s: empty counterparty per bank = %v", c.name, rev.EmptyCounterparty)
		}
		var shop *ReviewCategoryGroup
		for i, g := range rev.Uncategorized {
			if strings.Contains(strings.ToLower(g.LabelText), "beispielsoft") {
				shop = &rev.Uncategorized[i]
			}
		}
		if shop == nil || shop.Count != len(shopRows) || shop.GroupedBy == "counterparty" || shop.GroupedBy == "bank" ||
			shop.First != "2026-11-05" || shop.Last != "2026-11-06" {
			t.Errorf("%s: the nameless shop's group = %+v", c.name, shop)
		}
	}

	// Narrowed: text, whose, and sums of the same set.
	got, total := uncatAll(t, f.svc, a, QueryTransactionsInput{Text: "REWE"})
	if len(got) != 1 || total != 1 {
		t.Errorf("uncategorized REWE = %+v %d", got, total)
	}
	got, _ = uncatAll(t, f.svc, b, QueryTransactionsInput{Whose: "mine"})
	if ids := refIDs(got); !slices.Equal(ids, []uuid.UUID{bakery}) {
		t.Errorf("spouse's own = %v", ids)
	}
	sums, err := queryForAgent(ctx, f.svc, a, QueryTransactionsInput{Uncategorized: true, GroupBy: "category"})
	if err != nil || len(sums.Groups) != 1 || sums.Groups[0].Count != int64(len(wantA)) {
		t.Errorf("uncategorized sums = %+v, %v", sums, err)
	}
	f.markCategorized(t, a, rewe)
	if got, total := uncatAll(t, f.svc, b, QueryTransactionsInput{}); total != len(wantB)-1 || len(got) != total {
		t.Errorf("after categorising: %d of %d", len(got), total)
	}
}

// markCategorized sets a category by hand on a booking.
func (f *fixture) markCategorized(t *testing.T, s scope.Scope, id uuid.UUID) {
	t.Helper()
	if _, _, err := f.svc.Categorize(context.Background(), s, id, CategoryChange{Category: "groceries"}); err != nil {
		t.Fatal(err)
	}
}

func TestGroupUncategorizedReachesNameless(t *testing.T) {
	d := func(s string) time.Time { x, _ := time.Parse(time.DateOnly, s); return x }
	rows := []uncatRow{
		{ID: uuid.New(), Date: d("2026-11-09"), Counterparty: " REWE Markt ", Bank: "Musterbank", Suggested: "groceries"},
		{ID: uuid.New(), Date: d("2026-11-08"), Counterparty: "rewe markt", Bank: "Musterbank", Suggested: "groceries"},
		{ID: uuid.New(), Date: d("2026-11-07"), MerchantKey: "zalando", MerchantName: "Zalando", Bank: "Klarna"},
		{ID: uuid.New(), Date: d("2026-11-06"), Purpose: "Purchase at Beispielsoft", Bank: "Klarna", Suggested: "software"},
		{ID: uuid.New(), Date: d("2026-11-05"), Purpose: "Einkauf bei beispielsoft", Bank: "Klarna"},
		{ID: uuid.New(), Date: d("2026-11-04"), DisplayName: "Kartenzahlung …1234", Bank: "Sparkasse Musterstadt"},
		{ID: uuid.New(), Date: d("2026-11-03"), Purpose: "SVWZ 123", Bank: "Sparkasse Musterstadt"},
		{ID: uuid.New(), Date: d("2026-11-02"), Purpose: "", Bank: "Sparkasse Musterstadt"},
		{ID: uuid.New(), Date: d("2026-11-01"), Counterparty: "PayPal Europe S.a.r.l. et Cie S.C.A", Bank: "Musterbank"},
	}
	gs := groupUncategorized(rows)
	by := map[string]*uncatGroup{}
	n := 0
	for _, g := range gs {
		by[g.GroupedBy+"|"+strings.ToLower(g.LabelText)] = g
		n += g.Count
	}
	if n != len(rows) || len(gs) != 6 {
		t.Fatalf("groups = %d covering %d", len(gs), n)
	}
	if g := by["counterparty|rewe markt"]; g == nil || g.Count != 2 || g.SuggestedCategory != "groceries" ||
		g.CounterpartyText != "rewe markt" || g.ruleField != FieldCounterparty || g.First != "2026-11-08" || g.Last != "2026-11-09" {
		t.Errorf("counterparty group = %+v", g)
	}
	if gs[0] != by["counterparty|rewe markt"] && gs[0] != by["purpose_shop|beispielsoft"] {
		t.Errorf("the biggest group first: %+v", gs[0])
	}
	if g := by["merchant|zalando"]; g == nil || g.ruleField != FieldMerchant {
		t.Errorf("merchant group = %+v", g)
	}
	if g := by["purpose_shop|beispielsoft"]; g == nil || g.Count != 2 || g.SuggestedCategory != "software" {
		t.Errorf("purpose shop group = %+v", g)
	}
	if g := by["display_name|kartenzahlung …1234"]; g == nil || g.ruleField != "" {
		t.Errorf("display name group = %+v", g)
	}
	if g := by["bank|sparkasse musterstadt"]; g == nil || g.Count != 2 {
		t.Errorf("bank group = %+v", g)
	}
	// An intermediary's group proposes no rule.
	if g := by["counterparty|paypal europe s.a.r.l. et cie s.c.a"]; g == nil || g.ruleField != "" || len(g.toolGroup().Fix) != 1 {
		t.Errorf("intermediary group = %+v", g)
	}

	// Paging by size: a tiny budget gives one group a page, and the pages cover every group once.
	var seen []string
	offset := 0
	for range len(gs) + 1 {
		var out ReviewOut
		pageUncategorized(&out, gs, offset, 1)
		if len(out.Uncategorized) != 1 || out.UncategorizedGroupsTotal != len(gs) || out.UncategorizedTotal != len(rows) {
			t.Fatalf("page at %d = %+v", offset, out)
		}
		seen = append(seen, out.Uncategorized[0].GroupedBy+"|"+out.Uncategorized[0].LabelText)
		if !out.UncategorizedTruncated {
			break
		}
		offset = out.UncategorizedNextOffset
	}
	if len(seen) != len(gs) {
		t.Errorf("pages = %v", seen)
	}
	var past ReviewOut
	pageUncategorized(&past, gs, len(gs), reviewPageBytes)
	if len(past.Uncategorized) != 0 || past.UncategorizedTruncated {
		t.Errorf("past the end = %+v", past)
	}

	// Many large groups: a page stays under the ceiling and says where to go on.
	var many []uncatRow
	for i := range 3000 {
		many = append(many, uncatRow{ID: uuid.New(), Date: d("2026-11-01"), Counterparty: fmt.Sprintf("shop %d", i%60), Bank: "Musterbank"})
	}
	var out ReviewOut
	pageUncategorized(&out, groupUncategorized(many), 0, reviewPageBytes)
	if !out.UncategorizedTruncated || out.UncategorizedNextOffset != len(out.Uncategorized) || len(out.Uncategorized) == 0 {
		t.Fatalf("large page: %d groups, next %d", len(out.Uncategorized), out.UncategorizedNextOffset)
	}
}

type pagingQuerier struct{ items []Transaction }

func (q *pagingQuerier) ListTransactions(_ context.Context, _ scope.Scope, f TxFilter) (TxPage, error) {
	return TxPage{Items: q.items[:min(f.Limit, len(q.items))], NextCursor: "end-of-db-page"}, nil
}

func (q *pagingQuerier) Aggregate(context.Context, scope.Scope, TxFilter, GroupBy) ([]Group, error) {
	return nil, nil
}

func TestQueryToolPageStaysUnderCeiling(t *testing.T) {
	q := &pagingQuerier{}
	for i := range 100 {
		tx := sampleTx()
		tx.BookingDate = tx.BookingDate.AddDate(0, 0, -i)
		tx.Purpose = strings.Repeat("Verwendungszweck ", 40)
		tx.Counterparty = strings.Repeat("Gegenpartei ", 10)
		tx.Amount = decimal.NewFromInt(int64(-i))
		q.items = append(q.items, tx)
	}
	out, err := queryForAgent(context.Background(), q, me, QueryTransactionsInput{Uncategorized: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	n := len(out.Transactions)
	if n == 0 || n == 100 || !out.More {
		t.Fatalf("page of %d rows, more %v", n, out.More)
	}
	// The next page starts right after the last row shown.
	c, err := decodeCursor(out.NextCursor)
	if err != nil || c.ID != q.items[n-1].ID {
		t.Fatalf("next cursor %+v, %v; last shown %s", c, err, q.items[n-1].ID)
	}
	if out.Total != nil {
		t.Error("total without a counter")
	}
}
