package finance

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestBankSyncNeverAsksBeforeHistoryStart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	f.start.set(day("2026-11-10"))
	// The bank returns an older booking anyway: it is skipped and counted.
	f.provider.txs = []RawTransaction{raw("2026-11-05", "-9.00", "Old", "x"), raw("2026-11-15", "-12.00", "New", "y")}
	res, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false)
	if err != nil || res.Imported != 1 || res.SkippedOld != 1 {
		t.Fatalf("first sync = %+v %v", res, err)
	}
	if !f.provider.lastRange[0].Equal(day("2026-11-10")) {
		t.Fatalf("first sync from %v", f.provider.lastRange[0])
	}
	// Later syncs keep their week of overlap ...
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil || !f.provider.lastRange[0].Equal(day("2026-11-13")) {
		t.Fatalf("second sync from %v (%v)", f.provider.lastRange[0], err)
	}
	// ... but never reach before the date.
	f.start.set(day("2026-11-18"))
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil || !f.provider.lastRange[0].Equal(day("2026-11-18")) {
		t.Fatalf("clamped sync from %v (%v)", f.provider.lastRange[0], err)
	}
	// A re-sync after the date moved earlier asks from the date, whatever was synced before.
	f.start.set(day("2025-03-01"))
	f.provider.txs = append(f.provider.txs, raw("2025-04-01", "-1.00", "Older", "z"))
	res, err = f.bank.Resync(ctx, f.hh.A, acct.ID)
	if err != nil || !f.provider.lastRange[0].Equal(day("2025-03-01")) || res.Imported != 2 || res.Duplicates != 1 {
		t.Fatalf("resync = %+v from %v (%v)", res, f.provider.lastRange[0], err)
	}
	// A bank refusing that much history is asked again for the fallback window only.
	f.provider.refuseBefore = day("2026-06-01")
	calls := f.provider.txCalls
	if _, err := f.bank.Resync(ctx, f.hh.A, acct.ID); err != nil {
		t.Fatalf("resync with refused range: %v", err)
	}
	if f.provider.txCalls != calls+2 || !f.provider.lastRange[0].Equal(day("2026-08-22")) {
		t.Fatalf("fallback: calls=%d from %v", f.provider.txCalls-calls, f.provider.lastRange[0])
	}
	// Re-syncs are unattended: the two of today used the day's scheduled syncs, so the re-sync job
	// waits for the next day instead of calling the bank a third time (or being dropped).
	f.provider.refuseBefore = day("2000-01-01")
	calls = f.provider.txCalls
	args := SyncAccountArgs{ScopedArgs: jobs.Scoped(f.hh.A), AccountID: acct.ID, FromStart: true}
	sr, err := jobstest.Run(t, f.db, &SyncAccountWorker{bank: f.bank}, args, nil)
	if err != nil || sr.EventKind != river.EventKindJobSnoozed || f.provider.txCalls != calls {
		t.Fatalf("resync job over quota: %v %v, calls %d", sr, err, f.provider.txCalls-calls)
	}
	if d := f.bank.untilNextQuotaDay(); d <= 0 || d > 25*time.Hour {
		t.Fatalf("snooze for %v", d)
	}
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, true); !errors.Is(err, errQuota) {
		t.Fatalf("scheduled sync after two re-syncs: %v", err)
	}
	// The next day the re-sync job runs Resync.
	f.clock.Advance(24 * time.Hour)
	r, err := jobstest.Run(t, f.db, &SyncAccountWorker{bank: f.bank}, args, nil)
	if err != nil || !f.provider.lastRange[0].Equal(day("2025-03-01")) {
		t.Fatalf("resync job: %+v %v from %v", r, err, f.provider.lastRange[0])
	}
}

// Review fix: a catch-up must not be swallowed by a completed one of minutes ago (the date moved
// earlier twice), while unfinished ones still collapse.
func TestCatchUpJobsCollapseOnlyWithUnfinishedOnes(t *testing.T) {
	for _, o := range []river.InsertOpts{
		ResyncUserArgs{}.InsertOpts(),
		SyncAccountArgs{FromStart: true}.InsertOpts(),
	} {
		if !o.UniqueOpts.ByArgs || o.UniqueOpts.ByPeriod != 0 || slices.Contains(o.UniqueOpts.ByState, rivertype.JobStateCompleted) ||
			!slices.Contains(o.UniqueOpts.ByState, rivertype.JobStateAvailable) {
			t.Fatalf("unique opts = %+v", o.UniqueOpts)
		}
	}
	if o := (SyncAccountArgs{}).InsertOpts(); o.UniqueOpts.ByPeriod != 10*time.Minute {
		t.Fatalf("regular sync unique opts changed: %+v", o.UniqueOpts)
	}
}

func TestImportSkipsRowsBeforeHistoryStart(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.start.set(day("2026-11-10"))
	in := ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)}
	first, created, err := f.svc.Import(ctx, f.hh.A, in)
	// 18.11 and 15.11 are in range, 03.11 is older.
	if err != nil || !created || first.Imported != 2 || first.SkippedOld != 1 {
		t.Fatalf("import = %+v %v %v", first, created, err)
	}
	list, err := f.svc.ListImports(ctx, f.hh.A)
	if err != nil || len(list) != 1 || list[0].SkippedOld != 1 {
		t.Fatalf("imports = %+v %v", list, err)
	}
	// Same file, same date: the earlier import comes back unchanged.
	again, created, err := f.svc.Import(ctx, f.hh.A, in)
	if err != nil || created || again.ID != first.ID || again.Imported != 2 || again.SkippedOld != 1 {
		t.Fatalf("re-import = %+v %v %v", again, created, err)
	}
	// After moving the date earlier the same file brings in the skipped row.
	f.start.set(day("2026-11-01"))
	again, created, err = f.svc.Import(ctx, f.hh.A, in)
	if err != nil || !created || again.ID != first.ID || again.Imported != 3 || again.SkippedOld != 0 || again.Duplicates != 0 {
		t.Fatalf("re-import after moving earlier = %+v %v %v", again, created, err)
	}
	again, created, err = f.svc.Import(ctx, f.hh.A, in)
	if err != nil || created || again.Imported != 3 {
		t.Fatalf("third import = %+v %v %v", again, created, err)
	}
}

// Review fix: re-uploading a partly skipped file after the date moved later keeps its counts
// (rows imported before are not also counted as skipped).
func TestReimportAfterDateMovedLaterKeepsCounts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.start.set(day("2026-11-10"))
	in := ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)}
	first, _, err := f.svc.Import(ctx, f.hh.A, in)
	if err != nil || first.Imported != 2 || first.SkippedOld != 1 {
		t.Fatalf("import = %+v %v", first, err)
	}
	f.start.set(day("2026-11-16"))
	again, created, err := f.svc.Import(ctx, f.hh.A, in)
	if err != nil || created || again.ID != first.ID || again.Imported != 2 || again.SkippedOld != 1 {
		t.Fatalf("re-import after moving later = %+v %v %v", again, created, err)
	}
	list, err := f.svc.ListImports(ctx, f.hh.A)
	if err != nil || len(list) != 1 || list[0].Imported != 2 || list[0].SkippedOld != 1 {
		t.Fatalf("imports = %+v %v", list, err)
	}
}

func historyEvent(s scope.Scope, dir string) events.Event {
	payload, _ := json.Marshal(map[string]string{identport.PayloadHistoryStart: dir})
	return events.Event{ID: uuid.New(), Kind: identport.KindHouseholdUpdated, SubjectKind: identport.SubjectHousehold,
		SubjectID: s.HouseholdID, OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: scope.Household,
		Origin: "user", Payload: payload}
}

func TestHistoryHandlerResyncsEveryMemberWhenMovedEarlier(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.db.SeedHousehold(t) // another household: never touched
	h := &HistoryHandler{db: f.db, ins: f.jobs}

	if err := h.HandleEvent(ctx, historyEvent(f.hh.B, identport.HistoryStartLater)); err != nil {
		t.Fatal(err)
	}
	if got := jobsOf[ResyncUserArgs](f.jobs); len(got) != 0 {
		t.Fatalf("moved later queued %+v", got)
	}
	if err := h.HandleEvent(ctx, historyEvent(f.hh.B, identport.HistoryStartEarlier)); err != nil {
		t.Fatal(err)
	}
	got := jobsOf[ResyncUserArgs](f.jobs)
	want := map[scope.Scope]bool{f.hh.A: true, f.hh.B: true}
	if len(got) != 2 || !want[got[0].Scope()] || !want[got[1].Scope()] || got[0].Scope() == got[1].Scope() {
		t.Fatalf("resync jobs = %+v", got)
	}

	// Each member's job queues a from-start sync of their own linked accounts.
	acct := f.linked(t)
	f.jobs.args = nil
	if _, err := jobstest.Run(t, f.db, &ResyncUserWorker{db: f.db, ins: f.jobs}, ResyncUserArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[SyncAccountArgs](f.jobs)
	if len(syncs) != 1 || syncs[0].AccountID != acct.ID || !syncs[0].FromStart || syncs[0].Scheduled {
		t.Fatalf("sync jobs = %+v", syncs)
	}
	f.jobs.args = nil
	if _, err := jobstest.Run(t, f.db, &ResyncUserWorker{db: f.db, ins: f.jobs}, ResyncUserArgs{ScopedArgs: jobs.Scoped(f.hh.B)}, nil); err != nil {
		t.Fatal(err)
	}
	if syncs := jobsOf[SyncAccountArgs](f.jobs); len(syncs) != 0 {
		t.Fatalf("spouse job synced A's account: %+v", syncs)
	}
}
