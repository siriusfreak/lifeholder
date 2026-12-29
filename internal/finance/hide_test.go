package finance

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func txIDs(ts []Transaction) []uuid.UUID {
	out := make([]uuid.UUID, len(ts))
	for i, t := range ts {
		out[i] = t.ID
	}
	return out
}

func (f *fixture) share(t *testing.T, s scope.Scope, a Account, v scope.Visibility) Account {
	t.Helper()
	out, err := f.svc.UpdateAccount(context.Background(), s, a.ID, AccountPatch{Visibility: &v})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// spouseSees reports whether the other member reaches booking id through any of the readers that
// serve her: the list (every scope and the text search), one booking, the saved-view search and its
// export, the agent's/MCP's query tool, the ref resolver, the ports other modules read (subscriptions,
// tax, purchase register, settle) — all in her scope, under RLS.
func (f *fixture) spouseSees(t *testing.T, s scope.Scope, id uuid.UUID, text string) []string {
	t.Helper()
	ctx := context.Background()
	var where []string
	for _, ls := range []ListScope{ListAll, ListHousehold, ListMine} {
		if slices.Contains(txIDs(f.txs(t, s, TxFilter{Scope: ls})), id) {
			where = append(where, "list "+string(ls))
		}
	}
	if slices.Contains(txIDs(f.txs(t, s, TxFilter{Scope: ListAll, Query: text})), id) {
		where = append(where, "text search")
	}
	if _, err := f.svc.GetTransaction(ctx, s, id); err == nil {
		where = append(where, "get")
	} else if !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	page, _, err := f.svc.SearchTransactions(ctx, s, ViewFilter{Scope: ListAll, Counterparty: text}, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(txIDs(page.Items), id) {
		where = append(where, "view search")
	}
	var csv bytes.Buffer
	if _, err := f.svc.ExportTransactions(ctx, s, ViewFilter{Scope: ListAll}, &csv); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(csv.Bytes(), []byte(text)) {
		where = append(where, "export")
	}
	out, err := queryForAgent(ctx, f.svc, s, QueryTransactionsInput{Whose: "all", Text: text})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Transactions) > 0 {
		where = append(where, "query_transactions")
	}
	err = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		refs, err := Resolver{}.Resolve(ctx, tx, []uuid.UUID{id})
		if len(refs) > 0 {
			where = append(where, "resolver")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	bs, err := NewBookingReader(f.db).Bookings(ctx, s, port.BookingFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(bs, func(b port.Booking) bool { return b.ID == id }) {
		where = append(where, "bookings port")
	}
	os, err := NewTaxReader(f.db).Outflows(ctx, s, port.OutflowFilter{WithInflows: true})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(os, func(o port.Outflow) bool { return o.ID == id }) {
		where = append(where, "outflows port")
	}
	return where
}

func TestHideBookingFromSpouse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	derived := &recordingDerived{visibility: map[uuid.UUID]scope.Visibility{}}
	f.svc.cfg.Derived = []Derived{derived}
	a, b := f.hh.A, f.hh.B
	joint := f.account(t, a, "DE02120300000000202051", scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	private := f.account(t, a, "DE89370400440532013000", scope.Private)
	f.ingest(t, a, joint, raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"),
		raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"))
	f.ingest(t, a, private, raw("2026-11-04", "-9.99", "Netflix", "Abo"))
	all := f.txs(t, a, TxFilter{Scope: ListAll})
	gift, _ := byCounterparty(all, "Juwelier Schmidt")
	rewe, _ := byCounterparty(all, "REWE Markt")
	netflix, _ := byCounterparty(all, "Netflix")

	if where := f.spouseSees(t, b, gift.ID, "Juwelier"); len(where) == 0 {
		t.Fatal("before hiding the spouse should see the shared booking")
	}
	spouseBefore, err := f.svc.Summary(ctx, b, ListAll, t0.AddDate(0, -1, 0), t0, SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}

	// The spouse may not hide the owner's booking; nobody hides a private account's booking.
	if _, err := f.svc.SetTransactionHidden(ctx, b, rewe.ID, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse hiding: %v, want forbidden", err)
	}
	if _, err := f.svc.SetTransactionHidden(ctx, a, netflix.ID, true); !errors.Is(err, ErrHideNotShared) {
		t.Fatalf("hiding a private account's booking: %v, want not shared", err)
	}
	// Nor can she mark one by writing the row herself (co-owner guard).
	err = f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET hidden_by = 'user' WHERE id = $1`, rewe.ID)
		return err
	})
	if err == nil {
		t.Fatal("the spouse marked a shared booking hidden in SQL")
	}

	got, err := f.svc.SetTransactionHidden(ctx, a, gift.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.HiddenBy != HiddenByUser || got.Visibility != scope.Private {
		t.Fatalf("hidden booking = %s/%s", got.HiddenBy, got.Visibility)
	}
	if derived.visibility[gift.ID] != scope.Private {
		t.Fatalf("derived rows told %q, want private", derived.visibility[gift.ID])
	}
	if where := f.spouseSees(t, b, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("the spouse still sees the hidden booking through %v", where)
	}
	// Her totals lose exactly the hidden amount; her other shared booking stays.
	spouseAfter, err := f.svc.Summary(ctx, b, ListAll, t0.AddDate(0, -1, 0), t0, SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if d := spouseBefore.Expenses.Sub(spouseAfter.Expenses); !d.Equal(decimal.RequireFromString("-300")) {
		t.Fatalf("spouse's expenses changed by %s, want -300 (%s → %s)", d, spouseBefore.Expenses, spouseAfter.Expenses)
	}
	if where := f.spouseSees(t, b, rewe.ID, "REWE"); len(where) == 0 {
		t.Fatal("the other shared booking disappeared for the spouse")
	}
	totals, err := NewTaxReader(f.db).Totals(ctx, b, 2026, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range totals {
		if c.Amount.Equal(decimal.RequireFromString("-300")) {
			t.Fatalf("the spouse's tax totals hold the hidden amount: %+v", c)
		}
	}
	// The owner keeps it, marked, in «all» and «mine».
	for _, ls := range []ListScope{ListAll, ListMine} {
		mine, ok := byCounterparty(f.txs(t, a, TxFilter{Scope: ls}), "Juwelier Schmidt")
		if !ok || mine.HiddenBy != HiddenByUser {
			t.Fatalf("owner's %s list: %v %q", ls, ok, mine.HiddenBy)
		}
	}
	ownerAll, err := f.svc.Summary(ctx, a, ListAll, t0.AddDate(0, -1, 0), t0, SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if !ownerAll.Expenses.Equal(decimal.RequireFromString("-359.99")) {
		t.Fatalf("owner's expenses = %s, want unchanged -359.99", ownerAll.Expenses)
	}
	// The household hears that the account changed, nothing about the booking.
	if kinds := f.eventKinds(t, b, joint.ID); !slices.Contains(kinds, KindAccountUpdated) {
		t.Fatalf("spouse's events of the account: %v", kinds)
	}

	// Sharing the account again keeps it hidden; unsharing and sharing do not reveal it.
	joint = f.share(t, a, joint, scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	if where := f.spouseSees(t, b, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("re-sharing the account revealed the hidden booking through %v", where)
	}

	// «Показать снова».
	shown, err := f.svc.SetTransactionHidden(ctx, a, gift.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if shown.HiddenBy != "" || shown.Visibility != scope.Household {
		t.Fatalf("shown booking = %q/%s", shown.HiddenBy, shown.Visibility)
	}
	if derived.visibility[gift.ID] != scope.Household {
		t.Fatalf("derived rows told %q, want household", derived.visibility[gift.ID])
	}
	if where := f.spouseSees(t, b, gift.ID, "Juwelier"); len(where) == 0 {
		t.Fatal("the spouse does not see the booking shown again")
	}
}

func TestHideRuleHidesExistingAndNewBookings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.account(t, a, "DE02120300000000202051", scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	private := f.account(t, a, "DE89370400440532013000", scope.Private)
	f.ingest(t, a, joint, raw("2026-11-03", "-80.00", "Blumen Rosa GmbH", "Strauss"),
		raw("2026-11-05", "-20.00", "REWE Markt", "Einkauf"))
	f.ingest(t, a, private, raw("2026-11-03", "-12.00", "Blumen Rosa GmbH", "Karte"))
	flowers, _ := byCounterparty(f.txs(t, a, TxFilter{Scope: ListHousehold}), "Blumen Rosa GmbH")

	// The spouse cannot make a rule from the owner's booking.
	if _, _, err := f.svc.CreateHideRule(ctx, b, HideRuleInput{FromTransaction: &flowers.ID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse's rule: %v", err)
	}
	rule, n, err := f.svc.CreateHideRule(ctx, a, HideRuleInput{Field: HideCounterparty, Op: HideContains, Value: "Blumen Rosa",
		Label: "Blumen Rosa"})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || rule.Hidden != 1 {
		t.Fatalf("rule hid %d (%d), want the one shared booking", n, rule.Hidden)
	}
	if where := f.spouseSees(t, b, flowers.ID, "Blumen"); len(where) > 0 {
		t.Fatalf("spouse sees the booking the rule hid through %v", where)
	}
	// The private account's booking is untouched (private anyway, never marked).
	if p, _ := byCounterparty(f.txs(t, a, TxFilter{Scope: ListMine, AccountID: &private.ID}), "Blumen Rosa GmbH"); p.HiddenBy != "" {
		t.Fatalf("private account's booking marked %q", p.HiddenBy)
	}
	// The rule is the owner's alone: the spouse neither lists nor reads it.
	if rs, err := f.svc.ListHideRules(ctx, b); err != nil || len(rs) != 0 {
		t.Fatalf("spouse's rules: %v %v", rs, err)
	}
	err = f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM finance_hide_rules`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("the spouse reads %d hiding rules", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// A new booking from the same florist arrives hidden: never visible to the spouse, not even in
	// the import's event.
	f.ingest(t, a, joint, raw("2026-11-10", "-45.00", "BLUMEN ROSA GMBH", "Strauss 2"))
	var fresh Transaction
	for _, x := range f.txs(t, a, TxFilter{Scope: ListMine}) {
		if x.Purpose == "Strauss 2" {
			fresh = x
		}
	}
	if fresh.HiddenBy != HiddenByRule || fresh.HiddenRuleID == nil || *fresh.HiddenRuleID != rule.ID {
		t.Fatalf("new booking = %q %v", fresh.HiddenBy, fresh.HiddenRuleID)
	}
	if where := f.spouseSees(t, b, fresh.ID, "BLUMEN"); len(where) > 0 {
		t.Fatalf("spouse sees the new hidden booking through %v", where)
	}
	if kinds := f.eventKinds(t, b, fresh.ID); len(kinds) != 0 {
		t.Fatalf("spouse got events of the new hidden booking: %v", kinds)
	}
	// A booking to someone else stays shared.
	f.ingest(t, a, joint, raw("2026-11-11", "-5.00", "Bäckerei", "Brot"))
	if bread, ok := byCounterparty(f.txs(t, b, TxFilter{Scope: ListHousehold}), "Bäckerei"); !ok || bread.HiddenBy != "" {
		t.Fatal("an unrelated new booking did not stay shared")
	}

	// Removing the rule shows what it hid.
	shown, err := f.svc.DeleteHideRule(ctx, a, rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	if shown != 2 {
		t.Fatalf("shown %d, want 2", shown)
	}
	if where := f.spouseSees(t, b, fresh.ID, "BLUMEN"); len(where) == 0 {
		t.Fatal("the spouse does not see the bookings again after the rule went")
	}
	if _, err := f.svc.DeleteHideRule(ctx, b, rule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting a gone rule: %v", err)
	}
}

func TestHideRuleFromBooking(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	joint := f.account(t, a, "DE02120300000000202051", scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	f.ingest(t, a, joint, raw("2026-11-03", "-80.00", "Blumen Rosa GmbH", "Strauss"))
	x, _ := byCounterparty(f.txs(t, a, TxFilter{Scope: ListAll}), "Blumen Rosa GmbH")
	// The merchant is set by the categoriser; before it the rule takes the name.
	rule, n, err := f.svc.CreateHideRule(ctx, a, HideRuleInput{FromTransaction: &x.ID})
	if err != nil {
		t.Fatal(err)
	}
	if rule.Field != HideCounterparty || rule.Value != "blumen rosa gmbh" || rule.Label == "" || n != 1 {
		t.Fatalf("rule = %+v, hid %d", rule, n)
	}
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return setMerchant(ctx, tx, x.ID, Merchant{Key: "paypal", Name: "PayPal"})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CreateHideRule(ctx, a, HideRuleInput{FromTransaction: &x.ID}); !errors.Is(err, ErrHideIntermediary) {
		t.Fatalf("a rule from a PayPal-only booking: %v", err)
	}
}

func TestHiddenBookingsUndisclosedInReconciliation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.account(t, a, "DE02120300000000202051", scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	f.ingest(t, a, joint, raw("2026-11-02", "1000.00", "Arbeitgeber", "Gehalt"),
		raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"), raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"),
		raw("2026-11-04", "-20.00", "Juwelier Schmidt", "Gravur"))
	recon := NewReconcileService(f.svc, nil)
	day := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	before, err := recon.Suggest(ctx, b, joint.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range f.txs(t, a, TxFilter{Scope: ListAll}) {
		if x.Counterparty == "Juwelier Schmidt" {
			if _, err := f.svc.SetTransactionHidden(ctx, a, x.ID, true); err != nil {
				t.Fatal(err)
			}
		}
	}
	// Both members compute the same balance; the spouse learns only the day's sum.
	for _, s := range []scope.Scope{a, b} {
		got, err := recon.Suggest(ctx, s, joint.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Computed.Equal(before.Computed) || got.Bookings != before.Bookings {
			t.Fatalf("computed for %v = %s (%d), want %s (%d)", s.UserID, got.Computed, got.Bookings, before.Computed, before.Bookings)
		}
	}
	rec, err := recon.Reconcile(ctx, b, ReconcileInput{AccountID: joint.ID, AsOf: day, Statement: decimal.RequireFromString("630")})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Status != ReconcileMatched {
		t.Fatalf("spouse's reconciliation with hidden bookings = %s (computed %s)", rec.Status, rec.Computed)
	}
	// Showing one again changes nothing in the figures either.
	gift, _ := byCounterparty(f.txs(t, a, TxFilter{Scope: ListAll}), "Juwelier Schmidt")
	if _, err := f.svc.SetTransactionHidden(ctx, a, gift.ID, false); err != nil {
		t.Fatal(err)
	}
	list, err := recon.List(ctx, b, &joint.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].Drift.IsZero() || list[0].DriftCount != 0 {
		t.Fatalf("spouse's checkpoint drift after showing: %+v", list)
	}

	days, err := NewBookingReader(f.db).UndisclosedDays(ctx, b, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	var sum decimal.Decimal
	for _, d := range days {
		sum = sum.Add(d.Amount)
	}
	if len(days) != 1 || !days[0].Day.Equal(time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC)) ||
		!sum.Equal(decimal.RequireFromString(f.remainingHidden(t, a))) {
		t.Fatalf("spouse's undisclosed days = %+v", days)
	}
	if own, err := NewBookingReader(f.db).UndisclosedDays(ctx, a, time.Time{}); err != nil || len(own) != 0 {
		t.Fatalf("owner's undisclosed days = %+v %v", own, err)
	}
	// Unsharing the account drops what was disclosed about it.
	joint = f.share(t, a, joint, scope.Private)
	if days, err := NewBookingReader(f.db).UndisclosedDays(ctx, b, time.Time{}); err != nil || len(days) != 0 {
		t.Fatalf("undisclosed days of an unshared account = %+v %v", days, err)
	}
	err = f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM finance_undisclosed_days`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("spouse reads %d undisclosed rows of an unshared account", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// remainingHidden is the sum of a's hidden bookings.
func (f *fixture) remainingHidden(t *testing.T, a scope.Scope) string {
	t.Helper()
	var sum string
	err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT COALESCE(sum(amount), 0)::text FROM transactions WHERE hidden_by IS NOT NULL`).
			Scan(&sum)
	})
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func TestHiddenBookingDerivedRowsGoPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	joint := f.account(t, a, "DE02120300000000202051", scope.Private)
	joint = f.share(t, a, joint, scope.Household)
	f.ingest(t, a, joint, raw("2026-11-03", "-80.00", "Blumen Rosa GmbH", "Strauss"),
		raw("2026-11-04", "80.00", "Blumen Rosa GmbH", "Erstattung"))
	all := f.txs(t, a, TxFilter{Scope: ListAll})
	var buy, refund Transaction
	for _, x := range all {
		if x.Amount.IsNegative() {
			buy = x
		} else {
			refund = x
		}
	}
	// A shared link and a shared story member between the two (as the stories run would make).
	story := uuid.New()
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
			VALUES ($1, $2, 'household', 'transaction', $3, 'transaction', $4, 'refund')`, a.UserID, a.HouseholdID, refund.ID, buy.ID); err != nil {
			return err
		}
		for _, id := range []uuid.UUID{buy.ID, refund.ID} {
			if _, err := tx.Exec(ctx, `INSERT INTO finance_story_members (owner_id, household_id, visibility, tx_id, story_id, anchor_tx_id, net)
				VALUES ($1, $2, 'household', $3, $4, $5, 'purchase')`, a.UserID, a.HouseholdID, id, story, buy.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetTransactionHidden(ctx, a, buy.ID, true); err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		var links, members int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE to_id = $1 OR from_id = $1`, buy.ID).Scan(&links); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM finance_story_members WHERE story_id = $1`, story).Scan(&members); err != nil {
			return err
		}
		if links != 0 || members != 0 {
			t.Errorf("spouse still reads %d links and %d story members of the hidden booking", links, members)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The refund itself stays shared.
	if where := f.spouseSees(t, b, refund.ID, "Erstattung"); len(where) == 0 {
		t.Fatal("the refund disappeared for the spouse")
	}
}
