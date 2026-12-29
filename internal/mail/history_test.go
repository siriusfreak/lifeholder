package mail

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// syncedAccount links A's Gmail and runs the first sync and backfill to the end.
func (f *fixture) syncedAccount(t *testing.T) Account {
	t.Helper()
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	for {
		bf := jobsOf[BackfillArgs](f.jobs)
		if len(bf) == 0 {
			break
		}
		f.jobs.reset()
		if err := f.syncer.Backfill(ctx, f.hh.A, bf[len(bf)-1]); err != nil {
			t.Fatal(err)
		}
	}
	return f.account(t, f.hh.A)
}

func TestBackfillQueryStartsAtHistoryStart(t *testing.T) {
	f := newFixture(t)
	day := 24 * time.Hour
	start := t0.AddDate(0, 0, -30)
	f.google.addMessage("0ld", start.Add(-time.Second), []string{"INBOX"}, rawMail("a@shop.example", "0ld", "x"))
	f.google.addMessage("ed6e", start, []string{"INBOX"}, rawMail("a@shop.example", "ed6e", "x"))
	f.google.addMessage("0e1", t0.Add(-day), []string{"INBOX"}, rawMail("a@shop.example", "0e1", "x"))
	f.syncedAccount(t)
	want := "list after:" + strconv.FormatInt(start.Unix()-1, 10)
	if !slices.Contains(f.google.calls, want) {
		t.Fatalf("calls = %v, want %q", f.google.calls, want)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"0e1", "ed6e"}) {
		t.Fatalf("stored = %v", got)
	}
}

func TestHistorySyncDropsMessagesBeforeHistoryStart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.syncedAccount(t)
	// History reports an old message (e.g. moved back to the inbox) next to a new one.
	f.google.addMessage("a0c1e0", t0.AddDate(-2, 0, 0), []string{"INBOX"}, rawMail("a@shop.example", "2024", "x"))
	f.google.addMessage("f2e5", t0.Add(-time.Minute), []string{"INBOX"}, rawMail("a@shop.example", "now", "x"))
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"f2e5"}) {
		t.Fatalf("stored = %v", got)
	}
	// The history id still moves past the dropped message.
	if got := f.account(t, f.hh.A).HistoryID; got != 1002 {
		t.Fatalf("history id = %d", got)
	}
}

func TestExtendHistoryBackfillsTheGapOnly(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	oldStart := t0.AddDate(0, 0, -30)
	f.google.addMessage("d45", t0.AddDate(0, 0, -45), []string{"INBOX"}, rawMail("a@shop.example", "45", "x"))
	f.google.addMessage("d90", t0.AddDate(0, 0, -90), []string{"INBOX"}, rawMail("a@shop.example", "90", "x"))
	f.google.addMessage("d01", t0.AddDate(0, 0, -1), []string{"INBOX"}, rawMail("a@shop.example", "1", "x"))
	acc := f.syncedAccount(t)
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"d01"}) {
		t.Fatalf("stored = %v", got)
	}

	// Moved later: nothing to catch up.
	f.start.set(t0.AddDate(0, 0, -10))
	f.jobs.reset()
	if err := f.syncer.ExtendHistory(ctx, f.hh.A, acc.ID); err != nil || len(f.jobs.args) != 0 {
		t.Fatalf("later date queued %v (%v)", f.jobs.args, err)
	}

	// Moved earlier: the finished backfill is extended by [new start, old start).
	newStart := t0.AddDate(0, 0, -60)
	f.start.set(newStart)
	if err := f.syncer.ExtendHistory(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	bf := jobsOf[BackfillArgs](f.jobs)
	if len(bf) != 1 || bf[0].After != newStart.Unix() || bf[0].Before != oldStart.Unix()+1 {
		t.Fatalf("catch-up jobs = %+v", bf)
	}
	st := f.account(t, f.hh.A)
	if st.BackfillStatus != BackfillRunning || !st.BackfillAfter.Equal(newStart) || st.HistoryID != acc.HistoryID {
		t.Fatalf("account after extend = %+v", st)
	}
	// A page of the earlier run is stale now and does nothing.
	if err := f.syncer.Backfill(ctx, f.hh.A, BackfillArgs{AccountID: acc.ID, After: oldStart.Unix(), Page: 3}); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); len(got) != 1 {
		t.Fatalf("stale page ingested: %v", got)
	}
	f.google.calls = nil
	f.jobs.reset()
	if err := f.syncer.Backfill(ctx, f.hh.A, bf[0]); err != nil {
		t.Fatal(err)
	}
	want := "list after:" + strconv.FormatInt(newStart.Unix()-1, 10) + " before:" + strconv.FormatInt(oldStart.Unix()+1, 10)
	if !slices.Contains(f.google.calls, want) {
		t.Fatalf("calls = %v, want %q", f.google.calls, want)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"d01", "d45"}) {
		t.Fatalf("stored after catch-up = %v", got)
	}
	st = f.account(t, f.hh.A)
	if st.BackfillStatus != BackfillDone || st.BackfillCount != 2 {
		t.Fatalf("account after catch-up = %+v", st)
	}
	// Covered now: a second catch-up is a no-op.
	f.jobs.reset()
	if err := f.syncer.ExtendHistory(ctx, f.hh.A, acc.ID); err != nil || len(f.jobs.args) != 0 {
		t.Fatalf("repeated catch-up queued %v (%v)", f.jobs.args, err)
	}
}

func householdEvent(s scope.Scope, dir string) events.Event {
	payload, _ := json.Marshal(map[string]string{identport.PayloadHistoryStart: dir})
	return events.Event{ID: uuid.New(), Kind: identport.KindHouseholdUpdated, SubjectKind: identport.SubjectHousehold,
		SubjectID: s.HouseholdID, OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: scope.Household,
		Origin: "user", Payload: payload}
}

func TestHistoryHandlerQueuesCatchUpForEveryAccountOfTheHousehold(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	accA := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	accB := f.mustLink(t, f.hh.B, "sub-b", port.CapGmail)
	other := f.db.SeedHousehold(t)
	f.mustLink(t, other.A, "sub-x", port.CapGmail)
	h := NewHistoryHandler(f.db, f.jobs)

	for _, dir := range []string{identport.HistoryStartLater, ""} {
		f.jobs.reset()
		e := householdEvent(f.hh.A, dir)
		if dir == "" {
			e.Payload = nil
		}
		if err := h.HandleEvent(ctx, e); err != nil || len(f.jobs.args) != 0 {
			t.Fatalf("%q: queued %v (%v)", dir, f.jobs.args, err)
		}
	}

	f.jobs.reset()
	if err := h.HandleEvent(ctx, householdEvent(f.hh.A, identport.HistoryStartEarlier)); err != nil {
		t.Fatal(err)
	}
	got := jobsOf[ExtendHistoryArgs](f.jobs)
	want := map[uuid.UUID]scope.Scope{accA.ID: f.hh.A, accB.ID: f.hh.B}
	if len(got) != len(want) {
		t.Fatalf("jobs = %+v", got)
	}
	for _, j := range got {
		// Each account is caught up in its owner's scope, the spouse's included.
		if s, ok := want[j.AccountID]; !ok || j.Scope() != s {
			t.Errorf("job %+v, want scope %+v", j, s)
		}
	}
}

// Review fix: a date moved later while a backfill runs must not leave the run's earlier bound
// recorded as covered, or moving the date back finds nothing to catch up.
func TestBackfillRestartsWhenDateMovedLaterMidRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	early, late := t0.AddDate(0, 0, -60), t0.AddDate(0, 0, -30)
	f.google.addMessage("d45", t0.AddDate(0, 0, -45), []string{"INBOX"}, rawMail("a@shop.example", "45", "x"))
	f.google.addMessage("d01", t0.AddDate(0, 0, -1), []string{"INBOX"}, rawMail("a@shop.example", "1", "x"))
	f.start.set(early)
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	if err := f.syncer.SyncAccount(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	page := jobsOf[BackfillArgs](f.jobs)
	if len(page) != 1 || page[0].After != early.Unix() {
		t.Fatalf("first page = %+v", page)
	}
	// The date moves later before the page runs: the run restarts from the new date.
	f.start.set(late)
	f.jobs.reset()
	f.google.calls = nil
	if err := f.syncer.Backfill(ctx, f.hh.A, page[0]); err != nil {
		t.Fatal(err)
	}
	if len(f.google.calls) != 0 {
		t.Fatalf("stale run listed Gmail: %v", f.google.calls)
	}
	page = jobsOf[BackfillArgs](f.jobs)
	if st := f.account(t, f.hh.A); len(page) != 1 || page[0].After != late.Unix() || !st.BackfillAfter.Equal(late) {
		t.Fatalf("restarted page = %+v, bound %v", page, st.BackfillAfter)
	}
	f.jobs.reset()
	if err := f.syncer.Backfill(ctx, f.hh.A, page[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"d01"}) {
		t.Fatalf("stored = %v", got)
	}
	// Moving the date back now catches up the gap the restarted run never read.
	f.start.set(early)
	f.jobs.reset()
	if err := f.syncer.ExtendHistory(ctx, f.hh.A, acc.ID); err != nil {
		t.Fatal(err)
	}
	bf := jobsOf[BackfillArgs](f.jobs)
	if len(bf) != 1 || bf[0].After != early.Unix() || bf[0].Before != late.Unix()+1 {
		t.Fatalf("catch-up = %+v", bf)
	}
	f.jobs.reset()
	if err := f.syncer.Backfill(ctx, f.hh.A, bf[0]); err != nil {
		t.Fatal(err)
	}
	if got := f.gmailIDs(t, f.hh.A); !slices.Equal(got, []string{"d01", "d45"}) {
		t.Fatalf("stored after catch-up = %v", got)
	}
}

// Review fix: two page chains on one cursor (a page queued before runs carried their bound, next
// to a restarted run) must not both advance it; and a page of a restarted run changes nothing.
func TestAdvanceBackfillOnlyFromTheCursorAndBoundItRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acc := f.mustLink(t, f.hh.A, "sub-a", port.CapGmail)
	bound := t0.AddDate(0, 0, -30)
	advance := func(after time.Time, prev, next string) bool {
		t.Helper()
		var ok bool
		if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
			var err error
			ok, err = advanceBackfill(ctx, tx, acc.ID, after, prev, next, 1)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error { return startBackfill(ctx, tx, acc.ID, 7, bound) }); err != nil {
		t.Fatal(err)
	}
	if !advance(bound, "", "p1") {
		t.Fatal("first chain did not advance")
	}
	if advance(bound, "", "p1") {
		t.Fatal("second chain advanced the same cursor again")
	}
	if advance(bound.Add(time.Hour), "p1", "p2") {
		t.Fatal("a page of another run advanced the cursor")
	}
	if st := f.account(t, f.hh.A); st.BackfillCursor != "p1" || st.BackfillCount != 1 || st.BackfillStatus != BackfillRunning {
		t.Fatalf("account = %+v", st)
	}
	// A legacy page (no bound in its args) adopts the account's bound for the next page.
	f.jobs.reset()
	if err := f.syncer.Backfill(ctx, f.hh.A, BackfillArgs{AccountID: acc.ID, Page: 5}); err != nil {
		t.Fatal(err)
	}
	if st := f.account(t, f.hh.A); st.BackfillStatus != BackfillDone {
		t.Fatalf("legacy page did not finish the run: %+v", st)
	}
}

func TestHistoryStartIsLocalMidnight(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no tz data")
	}
	d := time.Date(2025, time.July, 1, 0, 0, 0, 0, time.UTC)
	got := localMidnight(d, berlin)
	if want := time.Date(2025, time.June, 30, 22, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("localMidnight = %v, want %v", got, want)
	}
	if !localMidnight(d, nil).Equal(d) {
		t.Fatal("nil location changed the date")
	}
	// The Gmail bound starts at local midnight, not two hours later.
	if q := gmailQuery(got, 0); q != "after:"+strconv.FormatInt(got.Unix()-1, 10) {
		t.Fatalf("query = %q", q)
	}
}
