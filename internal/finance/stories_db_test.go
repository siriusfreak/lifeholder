package finance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const ownSparIBAN = "DE75512108001245126199"

func p2p(date, amount, name, iban, purpose string) RawTransaction {
	r := raw(date, amount, name, purpose)
	r.CounterpartyIBAN = iban
	r.BankTxCode = "INCOMING_TRANSACTION"
	if r.Amount.Sign() < 0 {
		r.BankTxCode = "OUTGOING_TRANSACTION"
	}
	return r
}

func cardTx(date, amount, merchant string) RawTransaction {
	r := raw(date, amount, merchant, "")
	r.BankTxCode = "CARD_TRANSACTION"
	return r
}

func (f *fixture) findNamed(t *testing.T, s scope.Scope, account uuid.UUID, amount, counterparty string) Transaction {
	t.Helper()
	for _, x := range f.txs(t, s, TxFilter{AccountID: &account, Limit: 500}) {
		if x.Amount.Equal(decimal.RequireFromString(amount)) && x.Counterparty == counterparty {
			return x
		}
	}
	t.Fatalf("no booking of %s %q", amount, counterparty)
	return Transaction{}
}

func (f *fixture) stories(t *testing.T, s scope.Scope) StoryResult {
	t.Helper()
	res, err := f.svc.RunStories(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) setCategory(t *testing.T, s scope.Scope, id uuid.UUID, cat string) {
	t.Helper()
	if _, _, err := f.svc.Categorize(context.Background(), s, id, CategoryChange{Category: cat}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) periodSummary(t *testing.T, s scope.Scope, from, to string) Summary {
	t.Helper()
	sum, err := f.svc.Summary(context.Background(), s, ListAll, day(from), day(to), SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func categorySum(sum Summary, top string) decimal.Decimal {
	for _, c := range sum.ByCategory {
		if c.Category == top {
			return c.Amount
		}
	}
	return decimal.Zero
}

func (f *fixture) countRows(t *testing.T, s scope.Scope, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Concert tickets, the colleague's transfer, the money sent back, the organiser's refund two
// weeks later.
func TestStoriesTicketChain(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.hh.A
	tasks := &fakeTasks{}
	f.svc.cfg.StoryTasks = tasks
	f.clock.Set(time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC))
	spar := f.kindAccount(t, owner, "Sparkasse", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	f.ingest(t, owner, spar,
		cardTx("2026-09-14", "-58.40", "WWW.LINDENHOFBUEHNE-T"),
		p2p("2026-09-15", "58.40", "", colleagueIBAN, "Konzert am Lindenhof"),
		p2p("2026-09-17", "-58.40", "", colleagueIBAN, ""))
	tickets := f.findNamed(t, owner, spar.ID, "-58.40", "WWW.LINDENHOFBUEHNE-T")
	f.setCategory(t, owner, tickets.ID, "leisure.culture")
	resale := f.find(t, owner, spar.ID, "58.40")

	res := f.stories(t, owner)
	if res.Links != 2 || res.Members != 3 || res.Categorized != 2 {
		t.Fatalf("first run = %+v", res)
	}
	if again := f.stories(t, owner); again != (StoryResult{}) {
		t.Fatalf("second run = %+v", again)
	}
	got := f.find(t, owner, spar.ID, "58.40")
	if got.CategoryKey != catReimbursement || got.CategorySource != SourceStory || got.IsTransfer {
		t.Fatalf("resale = %s/%s transfer %v", got.CategoryKey, got.CategorySource, got.IsTransfer)
	}

	ts, err := f.svc.TransactionStory(ctx, owner, resale.ID)
	if err != nil || ts.Story == nil || !ts.CanEdit {
		t.Fatalf("story = %+v %v", ts, err)
	}
	st := ts.Story
	if st.Status != StoryOpen || st.Anchor != tickets.ID || len(st.Members) != 3 || !st.Shared {
		t.Fatalf("story = %+v", st)
	}
	money(t, st.Net, "-58.40")
	if len(st.Expectations) != 1 || st.Expectations[0].Kind != ExpectRefund || st.Expectations[0].Overdue {
		t.Fatalf("expectations = %+v", st.Expectations)
	}

	// September counts the tickets as leisure spending: the resale and its return are neither
	// income nor spending of their own.
	sep := f.periodSummary(t, owner, "2026-09-01", "2026-09-30")
	money(t, sep.Income, "0")
	money(t, sep.Expenses, "-58.40")
	money(t, categorySum(sep, "leisure"), "-58.40")
	if len(sep.ByCategory) != 1 {
		t.Fatalf("by category = %+v", sep.ByCategory)
	}

	// Two weeks later the refund is overdue: one private to-do, once.
	f.clock.Set(time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC))
	if res := f.stories(t, owner); res.Tasks != 1 {
		t.Fatalf("overdue run = %+v", res)
	}
	f.stories(t, owner)
	if len(tasks.tasks) != 1 || tasks.calls != 1 {
		t.Fatalf("tasks = %+v (%d calls)", tasks.tasks, tasks.calls)
	}
	for _, task := range tasks.tasks {
		if task.Visibility != scope.Private || task.Title != "Проверить возврат 58,40 € от WWW.LINDENHOFBUEHNE-T" {
			t.Fatalf("task = %+v", task)
		}
	}

	// The organiser refunds: linked, closed, the to-do closed; over both months the tickets cost nothing.
	f.ingest(t, owner, spar, p2p("2026-10-03", "58.40", "Lindenhofbuehne Events GmbH", "DE02120300000000202051",
		"Erstattung Konzert abgesagt"))
	f.clock.Set(time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC))
	if res := f.stories(t, owner); res.Links != 1 || res.Tasks != 1 {
		t.Fatalf("refund run = %+v", res)
	}
	if len(tasks.closed) != 1 {
		t.Fatalf("closed tasks = %v", tasks.closed)
	}
	ts, _ = f.svc.TransactionStory(ctx, owner, tickets.ID)
	if ts.Story == nil || ts.Story.Status != StoryClosed || len(ts.Story.Members) != 4 || len(ts.Story.Expectations) != 0 {
		t.Fatalf("after refund = %+v", ts.Story)
	}
	money(t, ts.Story.Net, "0")
	both := f.periodSummary(t, owner, "2026-09-01", "2026-10-31")
	money(t, both.Income, "0")
	money(t, both.Expenses, "0")
	money(t, categorySum(both, "leisure"), "0")
	oct := f.periodSummary(t, owner, "2026-10-01", "2026-10-31")
	money(t, oct.Expenses, "58.40")
	if list, err := f.svc.ListStories(ctx, owner, StoryOpen); err != nil || len(list) != 0 {
		t.Fatalf("open stories = %+v %v", list, err)
	}
}

// A person's category wins over the run's; the summary still nets the reimbursement.
func TestStoriesKeepManualCategoryAndNet(t *testing.T) {
	f := newFixture(t)
	owner := f.hh.A
	spar := f.kindAccount(t, owner, "Sparkasse", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Private)
	f.ingest(t, owner, spar,
		cardTx("2026-11-05", "-76.60", "Osteria Beispiel"),
		p2p("2026-11-06", "38.30", "Anna Schmidt", colleagueIBAN, "Essen Osteria Beispiel"),
		p2p("2026-11-08", "3000.00", "ACME Software GmbH", employerIBAN, "Gehalt November"))
	dinner := f.find(t, owner, spar.ID, "-76.60")
	f.setCategory(t, owner, dinner.ID, "dining.restaurant")
	half := f.find(t, owner, spar.ID, "38.30")
	f.setCategory(t, owner, half.ID, "income.refunds")
	f.setCategory(t, owner, f.find(t, owner, spar.ID, "3000.00").ID, "income.salary")
	f.stories(t, owner)
	if got := f.find(t, owner, spar.ID, "38.30"); got.CategoryKey != "income.refunds" || got.CategorySource != SourceUser {
		t.Fatalf("half = %s/%s", got.CategoryKey, got.CategorySource)
	}
	sum := f.periodSummary(t, owner, "2026-11-01", "2026-11-30")
	money(t, sum.Income, "3000")
	money(t, sum.Expenses, "-38.30")
	money(t, categorySum(sum, "dining"), "-38.30")
	// The category filter follows the purchase.
	dining, err := f.svc.Summary(context.Background(), owner, ListAll, day("2026-11-01"), day("2026-11-30"),
		SummaryFilter{Category: "dining"})
	if err != nil {
		t.Fatal(err)
	}
	money(t, dining.Expenses, "-38.30")
	money(t, dining.Income, "0")
}

// A story with a private end is the owner's alone: the spouse sees the shared booking as it is,
// no story, no netting, and cannot change it.
func TestStoriesPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, spouse := f.hh.A, f.hh.B
	joint := f.kindAccount(t, owner, "Gemeinschaftskonto", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	priv := f.kindAccount(t, owner, "Revolut", "Revolut", "DE89370400440532013000", KindChecking, scope.Private)
	f.ingest(t, owner, joint, cardTx("2026-11-10", "-40.00", "Kino am Markt"))
	f.ingest(t, owner, priv, p2p("2026-11-11", "20.00", "Mila K", friendIBAN, "Kino Anteil"))
	kino := f.find(t, owner, joint.ID, "-40.00")
	f.setCategory(t, owner, kino.ID, "leisure.culture")
	f.stories(t, owner)

	if n := f.countRows(t, owner, `SELECT count(*) FROM finance_story_members WHERE visibility = 'private'`); n != 2 {
		t.Fatalf("owner members private = %d", n)
	}
	if n := f.countRows(t, owner, `SELECT count(*) FROM evidence_links WHERE role = 'reimbursed_by' AND visibility = 'private'`); n != 1 {
		t.Fatalf("private link = %d", n)
	}
	money(t, categorySum(f.periodSummary(t, owner, "2026-11-01", "2026-11-30"), "leisure"), "-20")

	for _, q := range []string{`SELECT count(*) FROM finance_story_members`, `SELECT count(*) FROM evidence_links WHERE role = ANY($1)`} {
		var args []any
		if len(q) > 50 {
			args = append(args, storyRoles)
		}
		if n := f.countRows(t, spouse, q, args...); n != 0 {
			t.Fatalf("spouse sees %d rows: %s", n, q)
		}
	}
	ts, err := f.svc.TransactionStory(ctx, spouse, kino.ID)
	if err != nil || ts.Story != nil || ts.CanEdit || len(ts.Candidates) != 0 {
		t.Fatalf("spouse story = %+v %v", ts, err)
	}
	if list, err := f.svc.ListStories(ctx, spouse, ""); err != nil || len(list) != 0 {
		t.Fatalf("spouse stories = %+v %v", list, err)
	}
	money(t, categorySum(f.periodSummary(t, spouse, "2026-11-01", "2026-11-30"), "leisure"), "-40")
	if _, err := f.svc.CloseStory(ctx, spouse, kino.ID, true); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse close: %v", err)
	}
	if _, err := f.svc.LinkStoryTxs(ctx, spouse, kino.ID, kino.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("spouse self link: %v", err)
	}
	// A spouse's run changes nothing of the owner's.
	if res := f.stories(t, spouse); res != (StoryResult{}) {
		t.Fatalf("spouse run = %+v", res)
	}

	// Sharing the private account makes the story household-visible.
	shared := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, owner, priv.ID, AccountPatch{Visibility: &shared}); err != nil {
		t.Fatal(err)
	}
	f.stories(t, owner)
	ts, err = f.svc.TransactionStory(ctx, spouse, kino.ID)
	if err != nil || ts.Story == nil || !ts.Story.Shared || ts.Story.Members[1].Mine {
		t.Fatalf("shared story for the spouse = %+v %v", ts.Story, err)
	}
	money(t, categorySum(f.periodSummary(t, spouse, "2026-11-01", "2026-11-30"), "leisure"), "-20")

	// The owner's name for the person stays private.
	if err := f.svc.NamePerson(ctx, owner, ts.Story.Members[1].ID, "Мила"); err != nil {
		t.Fatal(err)
	}
	mine, _ := f.svc.TransactionStory(ctx, owner, kino.ID)
	theirs, _ := f.svc.TransactionStory(ctx, spouse, kino.ID)
	if mine.Story.Members[1].Name != "Мила" || theirs.Story.Members[1].Name != "Mila K" {
		t.Fatalf("names: owner %q spouse %q", mine.Story.Members[1].Name, theirs.Story.Members[1].Name)
	}
}

// Linking by hand, taking a booking out, the review queue, expectations and own-account pairs.
func TestStoriesManual(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner := f.hh.A
	spar := f.kindAccount(t, owner, "Sparkasse", "Sparkasse Musterstadt", ownSparIBAN, KindChecking, scope.Household)
	rev := f.kindAccount(t, owner, "Revolut", "Revolut", "DE89370400440532013000", KindChecking, scope.Household)
	f.ingest(t, owner, spar,
		cardTx("2026-11-02", "-59.90", "Snipes"),
		p2p("2026-11-04", "59.90", "Mila K", friendIBAN, ""),
		cardTx("2026-11-06", "-25.00", "Konditorei Buchwald"),
		p2p("2026-11-07", "-300.00", "Max Mustermann", "DE89370400440532013000", "Umbuchung"))
	f.ingest(t, owner, rev, raw("2026-11-07", "300.00", "Top up", "Sparkasse"))
	f.pair(t, owner)
	shoes := f.find(t, owner, spar.ID, "-59.90")
	in := f.find(t, owner, spar.ID, "59.90")
	cake := f.find(t, owner, spar.ID, "-25.00")
	f.stories(t, owner)

	// Only offered: «похоже на возмещение» in the review queue.
	sugg, err := f.svc.LinkSuggestions(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	var story *LinkSuggestion
	for i := range sugg {
		if sugg[i].Kind == LinkStory {
			story = &sugg[i]
		}
	}
	if story == nil || story.Reason != ReasonReimbursementLike || story.A.ID != shoes.ID || story.B.ID != in.ID {
		t.Fatalf("suggestions = %+v", sugg)
	}
	ts, _ := f.svc.TransactionStory(ctx, owner, shoes.ID)
	if ts.Story != nil || len(ts.Candidates) == 0 || ts.Candidates[0].Tx.ID != in.ID {
		t.Fatalf("candidates = %+v", ts)
	}
	if err := f.svc.ConfirmLink(ctx, owner, LinkStory, shoes.ID, in.ID); err != nil {
		t.Fatal(err)
	}
	ts, _ = f.svc.TransactionStory(ctx, owner, in.ID)
	if ts.Story == nil || len(ts.Story.Links) != 1 || ts.Story.Links[0].Role != RoleReimbursedBy || !ts.Story.Links[0].Manual {
		t.Fatalf("confirmed = %+v", ts.Story)
	}

	// Out of the story: never linked again (not even offered).
	if err := f.svc.RemoveFromStory(ctx, owner, in.ID); err != nil {
		t.Fatal(err)
	}
	f.stories(t, owner)
	if ts, _ := f.svc.TransactionStory(ctx, owner, in.ID); ts.Story != nil {
		t.Fatalf("after remove = %+v", ts.Story)
	}
	sugg, _ = f.svc.LinkSuggestions(ctx, owner)
	for _, s := range sugg {
		if s.Kind == LinkStory {
			t.Fatalf("offered again: %+v", s)
		}
	}
	// By hand the owner may still group them.
	if _, err := f.svc.LinkStoryTxs(ctx, owner, in.ID, shoes.ID, RoleReimbursedBy); err != nil {
		t.Fatal(err)
	}
	if n := f.countRows(t, owner, `SELECT count(*) FROM evidence_links WHERE role = 'reimbursed_by' AND from_id = $1 AND to_id = $2`,
		shoes.ID, in.ID); n != 1 {
		t.Fatalf("oriented link = %d", n)
	}

	// «Коллега должен мне 12,50» on the cake, alone: an open story of one booking.
	ts, err = f.svc.SetStoryExpectation(ctx, owner, cake.ID, StoryExpectationInput{Kind: ExpectOwed,
		Amount: decimal.RequireFromString("12.50"), Counterparty: "Аня"})
	if err != nil || ts.Story == nil || ts.Story.Status != StoryOpen || ts.Story.Expectations[0].Counterparty != "Аня" {
		t.Fatalf("owed = %+v %v", ts.Story, err)
	}
	if list, _ := f.svc.ListStories(ctx, owner, StoryOpen); len(list) != 1 || list[0].ID != cake.ID {
		t.Fatalf("open = %+v", list)
	}
	ts, _ = f.svc.CloseStory(ctx, owner, cake.ID, true)
	if ts.Story.Status != StoryClosed || !ts.Story.ClosedByHand {
		t.Fatalf("closed = %+v", ts.Story)
	}
	ts, _ = f.svc.ClearStoryExpectation(ctx, owner, cake.ID, ExpectOwed)
	if ts.Story == nil {
		t.Fatal("the closed mark keeps the story")
	}

	// Transfers between own accounts are never part of a story.
	transfer := f.find(t, owner, spar.ID, "-300.00")
	if !transfer.IsTransfer {
		t.Fatal("not paired")
	}
	if _, err := f.svc.LinkStoryTxs(ctx, owner, transfer.ID, cake.ID, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("link transfer: %v", err)
	}
}
