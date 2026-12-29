package finance

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Hiding a booking from some members (ADR 0008 §3, roadmap H6): the RLS isolation suite with three
// adults. A is the owner of the shared account, B the member it is hidden from, C the member it is
// left to.

type threeAdults struct {
	*fixture
	h       dbtest.HouseholdN
	a, b, c scope.Scope
	joint   Account
}

func newThreeAdults(t *testing.T) threeAdults {
	t.Helper()
	f := newFixture(t)
	h := f.db.SeedHouseholdN(t, 3, 0)
	x := threeAdults{fixture: f, h: h, a: h.Adults[0], b: h.Adults[1], c: h.Adults[2]}
	x.joint = f.share(t, x.a, f.account(t, x.a, "DE02120300000000202051", scope.Private), scope.Household)
	return x
}

// row is the stored booking as its owner reads it: visibility and list as written.
func (x threeAdults) row(t *testing.T, id uuid.UUID) (vis string, hiddenBy string, from []uuid.UUID) {
	t.Helper()
	err := x.db.InScope(context.Background(), x.a, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT visibility, COALESCE(hidden_by, ''), hidden_from FROM transactions WHERE id = $1`,
			id).Scan(&vis, &hiddenBy, &from)
	})
	if err != nil {
		t.Fatal(err)
	}
	return vis, hiddenBy, from
}

func (x threeAdults) find(t *testing.T, s scope.Scope, counterparty string) Transaction {
	t.Helper()
	tx, ok := byCounterparty(x.txs(t, s, TxFilter{Scope: ListAll}), counterparty)
	if !ok {
		t.Fatalf("%s not in the list of %v", counterparty, s.UserID)
	}
	return tx
}

func TestHideBookingFromSomeMembers(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	derived := &recordingDerived{visibility: map[uuid.UUID]scope.Visibility{}}
	x.svc.cfg.Derived = []Derived{derived}
	x.ingest(t, x.a, x.joint, raw("2026-11-03", "-50.00", "REWE Markt", "Einkauf"),
		raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"))
	gift := x.find(t, x.a, "Juwelier Schmidt")
	rewe := x.find(t, x.a, "REWE Markt")
	for _, s := range []scope.Scope{x.b, x.c} {
		if where := x.spouseSees(t, s, gift.ID, "Juwelier"); len(where) == 0 {
			t.Fatal("before hiding every member sees the shared booking")
		}
	}

	// Only other members of the household; not the owner, not someone of another household.
	stranger := x.db.SeedHousehold(t).A
	for _, from := range [][]uuid.UUID{{x.a.UserID}, {stranger.UserID}, {x.b.UserID, stranger.UserID}} {
		if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, from); !errors.Is(err, ErrHideMembers) {
			t.Fatalf("hiding from %v: %v, want ErrHideMembers", from, err)
		}
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.c, rewe.ID, []uuid.UUID{x.b.UserID}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("a member hiding the owner's booking: %v, want forbidden", err)
	}

	got, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID, x.b.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if got.HiddenBy != HiddenByUser || !slices.Equal(got.HiddenFrom, []uuid.UUID{x.b.UserID}) || got.Visibility != scope.Private {
		t.Fatalf("hidden from B = %s %v %s", got.HiddenBy, got.HiddenFrom, got.Visibility)
	}
	if vis, by, from := x.row(t, gift.ID); vis != "household" || by != "user" || !slices.Equal(from, []uuid.UUID{x.b.UserID}) {
		t.Fatalf("stored row = %s %s %v, want household user [B]", vis, by, from)
	}
	if derived.visibility[gift.ID] != scope.Private {
		t.Fatalf("derived rows told %q, want private", derived.visibility[gift.ID])
	}
	if where := x.spouseSees(t, x.b, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("B still sees the booking hidden from her through %v", where)
	}
	// C still reads it, as the owner's private booking without the mark: nothing C derives is shared.
	where := x.spouseSees(t, x.c, gift.ID, "Juwelier")
	for _, want := range []string{"list all", "get", "resolver", "bookings port", "outflows port"} {
		if !slices.Contains(where, want) {
			t.Errorf("C does not see it through %s (sees %v)", want, where)
		}
	}
	if slices.Contains(where, "list household") {
		t.Errorf("the household list of C holds a booking not every member sees")
	}
	seen, err := x.svc.GetTransaction(ctx, x.c, gift.ID)
	if err != nil {
		t.Fatal(err)
	}
	if seen.Visibility != scope.Private || seen.HiddenBy != "" || seen.HiddenFrom != nil || seen.HiddenRuleID != nil {
		t.Fatalf("C reads %s %q %v", seen.Visibility, seen.HiddenBy, seen.HiddenFrom)
	}
	bs, err := NewBookingReader(x.db).Bookings(ctx, x.c, port.BookingFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, bk := range bs {
		if bk.ID == gift.ID && bk.Shared {
			t.Error("the bookings port tells C the booking is shared")
		}
	}
	os, err := NewTaxReader(x.db).Outflows(ctx, x.c, port.OutflowFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range os {
		if o.ID == gift.ID && (o.Shared || o.Hidden) {
			t.Errorf("the outflows port tells C shared=%v hidden=%v", o.Shared, o.Hidden)
		}
	}
	ownOs, err := NewTaxReader(x.db).Outflows(ctx, x.a, port.OutflowFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(ownOs, func(o port.Outflow) bool { return o.ID == gift.ID }); i < 0 || ownOs[i].Shared || !ownOs[i].Hidden {
		t.Errorf("the owner's outflow of it: %+v", ownOs)
	}
	// Neither B nor C can touch the list or the reason in SQL (B cannot even reach the row).
	err = x.db.InScope(ctx, x.b, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'shopping.other' WHERE id = $1`, gift.ID)
		if err == nil && tag.RowsAffected() != 0 {
			t.Errorf("B updated the booking hidden from her")
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = x.db.InScope(ctx, x.c, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET hidden_from = '{}' WHERE id = $1`, gift.ID)
		return err
	})
	if err == nil {
		t.Fatal("C changed whom the owner hid the booking from")
	}
	if where := x.spouseSees(t, x.b, rewe.ID, "REWE"); len(where) == 0 {
		t.Fatal("the other shared booking disappeared for B")
	}

	// From C instead: B sees it again, C no longer.
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.c.UserID}); err != nil {
		t.Fatal(err)
	}
	if where := x.spouseSees(t, x.c, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("C sees the booking now hidden from her through %v", where)
	}
	if where := x.spouseSees(t, x.b, gift.ID, "Juwelier"); !slices.Contains(where, "get") {
		t.Fatalf("B does not see the booking no longer hidden from her (%v)", where)
	}
	// From both others: the private booking, hidden from everyone (a member joining later too).
	got, err = x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.c.UserID, x.b.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if vis, by, from := x.row(t, gift.ID); vis != "private" || by != "user" || len(from) != 0 || got.HiddenFrom != nil {
		t.Fatalf("hidden from all others = %s %s %v", vis, by, from)
	}
	for _, s := range []scope.Scope{x.b, x.c} {
		if where := x.spouseSees(t, s, gift.ID, "Juwelier"); len(where) > 0 {
			t.Fatalf("%v sees the booking hidden from everyone through %v", s.UserID, where)
		}
	}

	// Back to B only, then unsharing the account: private, and private again once shared (never fewer).
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	x.joint = x.share(t, x.a, x.joint, scope.Private)
	if vis, by, from := x.row(t, gift.ID); vis != "private" || by != "user" || len(from) != 0 {
		t.Fatalf("after unsharing: %s %s %v", vis, by, from)
	}
	x.joint = x.share(t, x.a, x.joint, scope.Household)
	if where := x.spouseSees(t, x.c, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("re-sharing the account showed the booking to C through %v", where)
	}
	if where := x.spouseSees(t, x.b, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("re-sharing the account showed the booking to B through %v", where)
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}

	// «Показать снова»: everyone again.
	shown, err := x.svc.SetTransactionHidden(ctx, x.a, gift.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if vis, by, from := x.row(t, gift.ID); vis != "household" || by != "" || len(from) != 0 || shown.Visibility != scope.Household {
		t.Fatalf("shown again = %s %q %v", vis, by, from)
	}
	if derived.visibility[gift.ID] != scope.Household {
		t.Fatalf("derived rows told %q, want household", derived.visibility[gift.ID])
	}
	for _, s := range []scope.Scope{x.b, x.c} {
		if where := x.spouseSees(t, s, gift.ID, "Juwelier"); !slices.Contains(where, "list household") {
			t.Fatalf("%v does not see the booking shown again in the household list (%v)", s.UserID, where)
		}
	}
}

// The owner's own categorisations feed the LLM's examples per visibility (categorize.go): one of a
// booking hidden from some members is a private example, never one of the household batch.
func TestHiddenFromSomeFewShotIsPrivate(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-04", "-60.00", "REWE Markt", "Einkauf"))
	gift := x.find(t, x.a, "REWE Markt")
	// The categoriser derives the merchant; set it as it would.
	x.db.MustExec(t, x.a, `UPDATE transactions SET merchant_key = 'rewe', merchant_name = 'REWE' WHERE id = $1`, gift.ID)
	if _, _, err := x.svc.Categorize(ctx, x.a, gift.ID, CategoryChange{Category: "shopping.other"}); err != nil {
		t.Fatal(err)
	}
	examples := func(vis scope.Visibility) []string {
		var out []string
		if err := x.db.InScope(ctx, x.a, func(tx pgx.Tx) error {
			var err error
			out, err = fewShot(ctx, tx, vis)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := examples(scope.Household); len(got) != 1 || len(examples(scope.Private)) != 0 {
		t.Fatalf("a shared booking's example: household %v, private %v", got, examples(scope.Private))
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	if got := examples(scope.Household); len(got) != 0 {
		t.Errorf("the household batch learns from a booking hidden from B: %v", got)
	}
	if got := examples(scope.Private); len(got) != 1 {
		t.Errorf("the private batch's examples = %v, want the hidden booking's", got)
	}
}

// Two members: a list naming the other member is hiding from everyone, the private booking as
// before H6, so the existing household never gets a list.
func TestHideFromTheOtherOfTwoIsPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.share(t, f.hh.A, f.account(t, f.hh.A, "DE02120300000000202051", scope.Private), scope.Household)
	f.ingest(t, f.hh.A, joint, raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"))
	gift, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{Scope: ListAll}), "Juwelier Schmidt")
	got, err := f.svc.SetTransactionHiddenFrom(ctx, f.hh.A, gift.ID, []uuid.UUID{f.hh.B.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if got.HiddenBy != HiddenByUser || got.HiddenFrom != nil || got.Visibility != scope.Private {
		t.Fatalf("hidden from the other of two = %s %v %s", got.HiddenBy, got.HiddenFrom, got.Visibility)
	}
	var vis string
	var n int
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT visibility, cardinality(hidden_from) FROM transactions WHERE id = $1`, gift.ID).Scan(&vis, &n)
	})
	if err != nil || vis != "private" || n != 0 {
		t.Fatalf("stored = %s %d %v", vis, n, err)
	}
	if where := f.spouseSees(t, f.hh.B, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("B sees it through %v", where)
	}
}

func TestHiddenFromSomeUndisclosedPerMember(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-02", "1000.00", "Arbeitgeber", "Gehalt"),
		raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"), raw("2026-11-04", "-20.00", "Blumen Rosa", "Strauss"),
		raw("2026-11-05", "-7.00", "Kiosk", "Zeitung"))
	recon := NewReconcileService(x.svc, nil)
	before, err := recon.Suggest(ctx, x.a, x.joint.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The ring from B only, the flowers from everyone, the newspaper from C only.
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, x.find(t, x.a, "Juwelier Schmidt").ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.svc.SetTransactionHidden(ctx, x.a, x.find(t, x.a, "Blumen Rosa").ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, x.find(t, x.a, "Kiosk").ID, []uuid.UUID{x.c.UserID}); err != nil {
		t.Fatal(err)
	}
	// Every member computes the bank's balance; each learns only the sums of what is hidden from them.
	for _, s := range []scope.Scope{x.a, x.b, x.c} {
		got, err := recon.Suggest(ctx, s, x.joint.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Computed.Equal(before.Computed) || got.Bookings != before.Bookings {
			t.Errorf("computed for %v = %s (%d), want %s (%d)", s.UserID, got.Computed, got.Bookings, before.Computed, before.Bookings)
		}
	}
	sums := func(s scope.Scope) map[string]string {
		days, err := NewBookingReader(x.db).UndisclosedDays(ctx, s, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, d := range days {
			k := d.Day.Format(time.DateOnly)
			sum, _ := decimal.NewFromString(out[k] + "0")
			out[k] = sum.Add(d.Amount).StringFixed(2)
		}
		return out
	}
	if got := sums(x.b); len(got) != 1 || got["2026-11-04"] != "-320.00" {
		t.Errorf("B's undisclosed days = %v, want 11-04 -320.00 (ring and flowers)", got)
	}
	if got := sums(x.c); len(got) != 2 || got["2026-11-04"] != "-20.00" || got["2026-11-05"] != "-7.00" {
		t.Errorf("C's undisclosed days = %v, want 11-04 -20.00 (flowers), 11-05 -7.00 (newspaper)", got)
	}
	if got := sums(x.a); len(got) != 0 {
		t.Errorf("the owner's undisclosed days = %v", got)
	}
	// What the previous release reads (no member column) adds up the same: the policy hides the others' cells.
	for _, c := range []struct {
		s    scope.Scope
		want string
	}{{x.b, "-320.00"}, {x.c, "-27.00"}, {x.a, "0.00"}} {
		var sum string
		err := x.db.InScope(ctx, c.s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::numeric(14,2)::text FROM finance_undisclosed_days
				WHERE account_id = $1 AND owner_id <> lh_user_id()`, x.joint.ID).Scan(&sum)
		})
		if err != nil {
			t.Fatal(err)
		}
		if sum != c.want {
			t.Errorf("previous release's undisclosed sum for %v = %s, want %s", c.s.UserID, sum, c.want)
		}
	}
	// Unsharing drops every cell.
	x.joint = x.share(t, x.a, x.joint, scope.Private)
	for _, s := range []scope.Scope{x.b, x.c} {
		if got := sums(s); len(got) != 0 {
			t.Errorf("undisclosed days of an unshared account for %v = %v", s.UserID, got)
		}
	}
}

func TestHideRuleWithMembers(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-03", "-80.00", "Blumen Rosa GmbH", "Strauss"),
		raw("2026-11-05", "-20.00", "REWE Markt", "Einkauf"))
	old := x.find(t, x.a, "Blumen Rosa GmbH")
	if _, _, err := x.svc.CreateHideRule(ctx, x.a, HideRuleInput{FromTransaction: &old.ID,
		HiddenFrom: []uuid.UUID{x.a.UserID}}); !errors.Is(err, ErrHideMembers) {
		t.Fatalf("a rule hiding from its owner: %v", err)
	}
	rule, n, err := x.svc.CreateHideRule(ctx, x.a, HideRuleInput{FromTransaction: &old.ID, HiddenFrom: []uuid.UUID{x.b.UserID}})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 || !slices.Equal(rule.HiddenFrom, []uuid.UUID{x.b.UserID}) || rule.Hidden != 1 {
		t.Fatalf("rule = %+v, hid %d", rule, n)
	}
	// A new booking to the same payee arrives hidden from B only.
	x.ingest(t, x.a, x.joint, raw("2026-11-10", "-45.00", "Blumen Rosa GmbH", "Gesteck"))
	fresh := x.find(t, x.a, "Blumen Rosa GmbH")
	for _, id := range []uuid.UUID{old.ID, fresh.ID} {
		if vis, by, from := x.row(t, id); vis != "household" || by != "rule" || !slices.Equal(from, []uuid.UUID{x.b.UserID}) {
			t.Fatalf("booking %v = %s %s %v", id, vis, by, from)
		}
		if where := x.spouseSees(t, x.b, id, "Blumen"); len(where) > 0 {
			t.Fatalf("B sees a booking the rule hides from her through %v", where)
		}
		if where := x.spouseSees(t, x.c, id, "Blumen"); !slices.Contains(where, "get") {
			t.Fatalf("C does not see a booking the rule hides from B only (%v)", where)
		}
	}
	rules, err := x.svc.ListHideRules(ctx, x.a)
	if err != nil || len(rules) != 1 || !slices.Equal(rules[0].HiddenFrom, []uuid.UUID{x.b.UserID}) || rules[0].Hidden != 2 {
		t.Fatalf("rules = %+v %v", rules, err)
	}
	if others, err := x.svc.ListHideRules(ctx, x.c); err != nil || len(others) != 0 {
		t.Fatalf("C reads the owner's rules: %+v %v", others, err)
	}
	// The same rule for everyone: its bookings go private.
	if _, n, err = x.svc.CreateHideRule(ctx, x.a, HideRuleInput{FromTransaction: &old.ID}); err != nil || n != 2 {
		t.Fatalf("again for everyone: hid %d, %v", n, err)
	}
	for _, id := range []uuid.UUID{old.ID, fresh.ID} {
		if vis, by, from := x.row(t, id); vis != "private" || by != "rule" || len(from) != 0 {
			t.Fatalf("booking %v after the rule went to everyone = %s %s %v", id, vis, by, from)
		}
	}
	// Removing it shows them to everyone.
	if shown, err := x.svc.DeleteHideRule(ctx, x.a, rule.ID); err != nil || shown != 2 {
		t.Fatalf("delete: shown %d, %v", shown, err)
	}
	for _, s := range []scope.Scope{x.b, x.c} {
		if where := x.spouseSees(t, s, fresh.ID, "Blumen"); len(where) == 0 {
			t.Fatalf("%v does not see the booking shown again", s.UserID)
		}
	}
}

// What a booking hidden from some members leaves behind for them: history, splits, search chunks,
// events and debit alerts are private, also those made after the hiding.
func TestHiddenFromSomeDerivedRowsArePrivate(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"))
	gift := x.find(t, x.a, "Juwelier Schmidt")
	// A change while it is shared: household history every member reads.
	if _, _, err := x.svc.Categorize(ctx, x.a, gift.ID, CategoryChange{Category: "shopping.other"}); err != nil {
		t.Fatal(err)
	}
	historyOf := func(s scope.Scope) int {
		var n int
		err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM entity_changes WHERE table_name = 'transactions' AND row_id = $1`,
				gift.ID).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if historyOf(x.b) == 0 || historyOf(x.c) == 0 {
		t.Fatal("the shared booking's history is not household-visible before hiding")
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := x.svc.Categorize(ctx, x.a, gift.ID, CategoryChange{Category: "shopping.home"}); err != nil {
		t.Fatal(err)
	}
	if n := historyOf(x.b); n != 0 {
		t.Errorf("B reads %d history rows of the booking hidden from her", n)
	}
	if n := historyOf(x.c); n != 0 {
		t.Errorf("C reads %d history rows of a hidden booking (its history is private to the owner)", n)
	}
	if historyOf(x.a) < 2 {
		t.Error("the owner lost the booking's history")
	}
	// A split made now is private: neither B nor C reads its parts.
	splits := NewSplitService(x.svc, nil)
	if _, err := splits.SetTransactionSplit(ctx, x.a, gift.ID, SplitInput{Parts: []SplitPart{
		{Category: "shopping.home", Amount: decimal.RequireFromString("-250.00")},
		{Category: "shopping.other", Amount: decimal.RequireFromString("-50.00")}}}); err != nil {
		t.Fatal(err)
	}
	for _, s := range []scope.Scope{x.b, x.c} {
		var n int
		err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM finance_tx_splits WHERE tx_id = $1)
				+ (SELECT count(*) FROM finance_tx_split_parts WHERE tx_id = $1)`, gift.ID).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%v reads %d split rows of the hidden booking", s.UserID, n)
		}
	}
	// Its search chunk and the event of the change made while hidden are private.
	err := x.db.InScope(ctx, x.a, func(tx pgx.Tx) error {
		chunks, err := Chunker{}.Chunks(ctx, tx, gift.ID)
		if err != nil {
			return err
		}
		if len(chunks) != 1 || chunks[0].Visibility != scope.Private {
			t.Errorf("search chunk = %+v, want one private", chunks)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The event of the change made while hidden (shopping.home): the owner reads it, B and C do not.
	categoryEvents := func(s scope.Scope) int {
		var n int
		err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM events WHERE subject_id = $1 AND kind = 'finance.transaction_categorized'
				AND payload->>'category' = 'shopping.home'`, gift.ID).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if categoryEvents(x.a) == 0 {
		t.Fatal("the owner reads no category event of the change made while hidden: the check below proves nothing")
	}
	for _, s := range []scope.Scope{x.b, x.c} {
		if n := categoryEvents(s); n != 0 {
			t.Errorf("%v reads the category event of the hidden booking", s.UserID)
		}
	}
}

// The rollback check (ADR 0011 §3 step 7, roadmap H6): the previous release, started on the migrated
// database, cannot show a booking hidden from some members to them. Its readers are the ones of this
// release without the hidden_from column and the hidden_by tests of the "shared" filters; the
// RESTRICTIVE policy filters every one of them. Its writes keep working on the new schema.
func TestHiddenFromSomeRollbackToPreviousRelease(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"),
		raw("2026-11-05", "-20.00", "REWE Markt", "Einkauf"))
	gift := x.find(t, x.a, "Juwelier Schmidt")
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	prevColumns, ok := strings.CutSuffix(txColumns, ",\n\tt.hidden_from, COALESCE(t.owner_id = lh_user_id(), false)")
	if !ok {
		t.Fatal("txColumns no longer ends with H6's two columns: rebuild the previous release's list here")
	}
	prevWhere := strings.Replace(txFilterWhere, "t.visibility = 'household' AND t.hidden_by IS NULL", "t.visibility = 'household'", 1)
	prevList := `SELECT ` + prevColumns + txFrom + ` WHERE ` + prevWhere + ` ORDER BY t.booking_date DESC, t.id DESC`
	listed := func(s scope.Scope, ls ListScope) []uuid.UUID {
		var ids []uuid.UUID
		err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, prevList, txFilterArgs(TxFilter{Scope: ls})...)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				vals, err := rows.Values()
				if err != nil {
					return err
				}
				ids = append(ids, uuid.UUID(vals[0].([16]byte)))
			}
			return rows.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
		return ids
	}
	for _, ls := range []ListScope{ListAll, ListHousehold} {
		if slices.Contains(listed(x.b, ls), gift.ID) {
			t.Errorf("the previous release's %s list shows B the booking hidden from her", ls)
		}
		if !slices.Contains(listed(x.c, ls), gift.ID) {
			t.Errorf("the previous release's %s list does not show C the booking left to her", ls)
		}
	}
	// Any read of the row as B: by id, a join from her own pair side, an update reading it.
	err := x.db.InScope(ctx, x.b, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE id = $1 OR counterparty = 'Juwelier Schmidt'`,
			gift.ID).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("B reads %d rows of the booking hidden from her", n)
		}
		tag, err := tx.Exec(ctx, `UPDATE transactions SET needs_review = true WHERE id = $1`, gift.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Error("B's update reached the booking hidden from her")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The previous release's writes. Hiding from everyone leaves a booking already hidden alone.
	prevHide := `UPDATE transactions t SET visibility = 'private', hidden_by = 'user', hidden_rule_id = NULL
		FROM accounts a WHERE a.id = t.account_id AND t.id = ANY($1) AND t.owner_id = lh_user_id()
			AND a.visibility = 'household' AND a.kind <> 'cash' AND t.hidden_by IS NULL`
	prevShow := `UPDATE transactions t SET visibility = a.visibility, hidden_by = NULL, hidden_rule_id = NULL
		FROM accounts a WHERE a.id = t.account_id AND t.id = ANY($1) AND t.owner_id = lh_user_id()
			AND t.hidden_by IS NOT NULL`
	x.db.MustExec(t, x.a, prevHide, []uuid.UUID{gift.ID})
	if vis, _, from := x.row(t, gift.ID); vis != "household" || !slices.Equal(from, []uuid.UUID{x.b.UserID}) {
		t.Fatalf("the previous release's hiding changed the booking hidden from some: %s %v", vis, from)
	}
	// «Показать снова»: the list goes with the reason.
	x.db.MustExec(t, x.a, prevShow, []uuid.UUID{gift.ID})
	if vis, by, from := x.row(t, gift.ID); vis != "household" || by != "" || len(from) != 0 {
		t.Fatalf("after the previous release's show again: %s %q %v", vis, by, from)
	}
	if where := x.spouseSees(t, x.b, gift.ID, "Juwelier"); len(where) == 0 {
		t.Fatal("B does not see the booking shown again by the previous release")
	}
	// Unsharing the account the previous release's way (only the bookings that are not hidden): the
	// trigger makes the one hidden from some private.
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	x.db.MustExec(t, x.a, `UPDATE accounts SET visibility = 'private' WHERE id = $1`, x.joint.ID)
	x.db.MustExec(t, x.a, `UPDATE transactions SET visibility = 'private' WHERE account_id = $1 AND visibility <> 'private'
		AND hidden_by IS NULL`, x.joint.ID)
	if vis, by, from := x.row(t, gift.ID); vis != "private" || by != "user" || len(from) != 0 {
		t.Fatalf("after the previous release's unsharing: %s %q %v", vis, by, from)
	}
	if where := x.spouseSees(t, x.c, gift.ID, "Juwelier"); len(where) > 0 {
		t.Fatalf("C still reads the booking of the unshared account through %v", where)
	}
}

// The operator's step before an image older than H6 starts (testdata/rollback_hidden_from_some.sql):
// every booking hidden from some members becomes private, hidden from everyone, with its undisclosed
// sums and history kept right; nothing else changes, and it can be run again.
func TestHiddenFromSomeRollbackStep(t *testing.T) {
	sql, err := os.ReadFile("testdata/rollback_hidden_from_some.sql")
	if err != nil {
		t.Fatal(err)
	}
	step := string(sql)
	x := newThreeAdults(t)
	ctx := context.Background()
	x.ingest(t, x.a, x.joint, raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"),
		raw("2026-11-04", "-20.00", "Blumen Rosa", "Strauss"), raw("2026-11-05", "-7.00", "REWE Markt", "Einkauf"))
	gift, flowers, rewe := x.find(t, x.a, "Juwelier Schmidt"), x.find(t, x.a, "Blumen Rosa"), x.find(t, x.a, "REWE Markt")
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err := x.svc.SetTransactionHidden(ctx, x.a, flowers.ID, true); err != nil {
		t.Fatal(err)
	}
	undisclosed := func(s scope.Scope) string {
		var sum string
		if err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT COALESCE(sum(amount), 0)::numeric(14,2)::text FROM finance_undisclosed_days
				WHERE account_id = $1 AND owner_id <> lh_user_id()`, x.joint.ID).Scan(&sum)
		}); err != nil {
			t.Fatal(err)
		}
		return sum
	}
	if b, c := undisclosed(x.b), undisclosed(x.c); b != "-320.00" || c != "-20.00" {
		t.Fatalf("undisclosed before the step: B %s, C %s", b, c)
	}
	conn, err := pgx.Connect(ctx, x.db.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	for run := range 2 {
		if _, err := conn.Exec(ctx, step); err != nil {
			t.Fatalf("run %d of the step: %v", run+1, err)
		}
		if vis, by, from := x.row(t, gift.ID); vis != "private" || by != "user" || len(from) != 0 {
			t.Fatalf("run %d: the booking hidden from B = %s %q %v, want private user []", run+1, vis, by, from)
		}
		if vis, by, _ := x.row(t, flowers.ID); vis != "private" || by != "user" {
			t.Fatalf("run %d: the booking hidden from everyone = %s %q", run+1, vis, by)
		}
		if vis, by, _ := x.row(t, rewe.ID); vis != "household" || by != "" {
			t.Fatalf("run %d: the shared booking = %s %q", run+1, vis, by)
		}
		for _, s := range []scope.Scope{x.b, x.c} {
			if where := x.spouseSees(t, s, gift.ID, "Juwelier"); len(where) > 0 {
				t.Fatalf("run %d: %v still sees the booking through %v", run+1, s.UserID, where)
			}
		}
		// Every other member's figures still agree with the bank: both read both bookings as undisclosed now.
		if b, c := undisclosed(x.b), undisclosed(x.c); b != "-320.00" || c != "-320.00" {
			t.Fatalf("run %d: undisclosed after the step: B %s, C %s, want -320.00 each", run+1, b, c)
		}
	}
	var forced bool
	if err := conn.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid = 'transactions'::regclass`).
		Scan(&forced); err != nil {
		t.Fatal(err)
	}
	if !forced {
		t.Fatal("the step left transactions without FORCE ROW LEVEL SECURITY")
	}
}

// H6's two migrations go down and up again on a database without a booking hidden from some members,
// and refuse to go down while one exists (going down would show it to them).
func TestHiddenFromMigrationsDownAndUp(t *testing.T) {
	x := newThreeAdults(t)
	ctx := context.Background()
	cfg, err := pgx.ParseConfig(x.db.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDB(*cfg)
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS, goose.WithAllowOutofOrder(true),
		goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	columns := func() int {
		var n int
		if err := sqlDB.QueryRowContext(ctx, `SELECT count(*) FROM pg_attribute WHERE attname IN ('hidden_from', 'member_id')
				AND attrelid IN ('transactions'::regclass, 'finance_hide_rules'::regclass, 'finance_undisclosed_days'::regclass)
				AND NOT attisdropped`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	x.ingest(t, x.a, x.joint, raw("2026-11-04", "-300.00", "Juwelier Schmidt", "Ring"))
	gift := x.find(t, x.a, "Juwelier Schmidt")
	if _, err := x.svc.SetTransactionHidden(ctx, x.a, gift.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20270204120000); err != nil {
		t.Fatalf("down with a booking hidden from everyone: %v", err)
	}
	if n := columns(); n != 0 {
		t.Fatalf("after down: %d of H6's columns left", n)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := columns(); n != 3 {
		t.Fatalf("after up: %d of H6's 3 columns", n)
	}
	if _, err := x.svc.SetTransactionHiddenFrom(ctx, x.a, gift.ID, []uuid.UUID{x.b.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20270204120000); err == nil {
		t.Fatal("went down while a booking is hidden from some members")
	}
}
