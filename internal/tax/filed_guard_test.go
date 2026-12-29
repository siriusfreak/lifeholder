package tax

import (
	"context"
	"maps"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeFiled serves records by kind; a private record is visible to its owner only.
type fakeFiled struct {
	mu   sync.Mutex
	recs map[string]map[uuid.UUID]FiledRecord
}

func (f *fakeFiled) set(kind string, r FiledRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recs == nil {
		f.recs = map[string]map[uuid.UUID]FiledRecord{}
	}
	if f.recs[kind] == nil {
		f.recs[kind] = map[uuid.UUID]FiledRecord{}
	}
	r.Fields = maps.Clone(r.Fields)
	f.recs[kind][r.ID] = r
}

func (f *fakeFiled) drop(kind string, id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.recs[kind], id)
}

func (f *fakeFiled) FiledRecords(_ context.Context, s scope.Scope, kind string, ids []uuid.UUID) ([]FiledRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []FiledRecord
	for _, id := range ids {
		if r, ok := f.recs[kind][id]; ok && (r.Shared || r.OwnerID == s.UserID) {
			out = append(out, r)
		}
	}
	return out, nil
}

// seedItem stores a tax item of year with evidence links to a booking (as s, with vis).
func seedItem(t *testing.T, f *fixture, s scope.Scope, year int, vis scope.Visibility, kind string, subject uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, s, year)
		if err != nil {
			return err
		}
		var item uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description,
			amount, status, origin) VALUES ($1, $2, $3, $4, 'wk.arbeitsmittel', 'Monitor', 249.00, 'confirmed', 'manual') RETURNING id`,
			s.UserID, s.HouseholdID, string(vis), y.ID).Scan(&item); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id)
			VALUES ($1, $2, $3, 'tax_item', $4, $5, $6)`, s.UserID, s.HouseholdID, string(vis), item, kind, subject)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func setStatus(t *testing.T, f *fixture, s scope.Scope, year int, st YearStatus) {
	t.Helper()
	if _, err := f.svc.UpdateYear(context.Background(), s, year, YearPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
}

func guardFindings(t *testing.T, f *fixture, s scope.Scope, year int, statuses ...FindingStatus) []Finding {
	t.Helper()
	ctx := context.Background()
	var out []Finding
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		y, err := findYear(ctx, tx, year, false)
		if err != nil {
			return err
		}
		all, err := listFindings(ctx, tx, y.ID, statuses)
		for _, x := range all {
			if x.RuleID == RuleFiledChanged {
				out = append(out, x)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func mustGuard(t *testing.T, f *fixture, s scope.Scope) GuardStats {
	t.Helper()
	st, err := f.svc.GuardFiled(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Acceptance (§9.56): recategorising a booking behind a filed 2025 tax item creates the finding;
// putting it back resolves it; Evaluate leaves it alone; opening the year again drops baseline and
// finding.
func TestFiledGuardRecategorisedBooking(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	ev := &fakeFiled{}
	f.svc.WithFiledEvidence(ev)
	booking := uuid.New()
	fields := map[string]string{"date": "2025-03-02", "amount": "-249.00", "currency": "EUR", "category": "work.equipment",
		"tax_tag": "werbungskosten", "split": "", "account": "acc"}
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Shared: true, Label: "02.03.2025 Amazon -249.00 EUR", Fields: fields})
	seedItem(t, f, a, 2025, scope.Household, filedTransaction, booking)

	// Open year: nothing happens.
	if st := mustGuard(t, f, a); st.Years != 0 || st.Baselined != 0 {
		t.Fatalf("open year guarded: %+v", st)
	}
	setStatus(t, f, a, 2025, StatusFiled)
	if st := mustGuard(t, f, a); st.Years != 1 || st.Baselined != 1 || st.Open != 0 {
		t.Fatalf("baseline: %+v", st)
	}
	// The spouse sees the same shared baseline: nothing new.
	if st := mustGuard(t, f, b); st.Baselined != 0 || st.Open != 0 {
		t.Fatalf("spouse baseline: %+v", st)
	}

	changed := maps.Clone(fields)
	changed["category"], changed["tax_tag"] = "shopping.electronics", ""
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Shared: true, Label: "02.03.2025 Amazon -249.00 EUR", Fields: changed})
	if st := mustGuard(t, f, b); st.Open != 1 {
		t.Fatalf("change not found: %+v", st)
	}
	fs := guardFindings(t, f, a, 2025, FindingOpen)
	if len(fs) != 1 || fs[0].Visibility != scope.Household || fs[0].Severity != SevWarn {
		t.Fatalf("findings %+v", fs)
	}
	title, detail := RenderFinding(fs[0], LocaleRU)
	if !strings.Contains(title, "2025") || !strings.Contains(detail, "категория work.equipment → shopping.electronics") ||
		!strings.Contains(detail, "налоговая метка werbungskosten → —") {
		t.Fatalf("ru text %q / %q", title, detail)
	}
	if _, detail := RenderFinding(fs[0], LocaleEN); !strings.Contains(detail, "tax tag werbungskosten → —") {
		t.Fatalf("en text %q", detail)
	}
	if f.eventKinds(t, a, KindFindingCreated) != 1 {
		t.Fatal("finding_created not published")
	}
	// A second run keeps the one finding.
	if st := mustGuard(t, f, a); st.Open != 0 || st.Resolved != 0 {
		t.Fatalf("rerun: %+v", st)
	}
	// Evaluate does not resolve the guard's finding.
	if _, err := f.svc.Evaluate(context.Background(), a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if fs := guardFindings(t, f, a, 2025, FindingOpen); len(fs) != 1 {
		t.Fatalf("evaluate resolved the guard: %+v", fs)
	}

	// Back as filed: resolved.
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Shared: true, Label: "x", Fields: fields})
	if st := mustGuard(t, f, a); st.Resolved != 1 {
		t.Fatalf("not resolved: %+v", st)
	}
	if fs := guardFindings(t, f, a, 2025, FindingOpen); len(fs) != 0 {
		t.Fatalf("still open %+v", fs)
	}

	// Removed: the removed variant.
	ev.drop(filedTransaction, booking)
	mustGuard(t, f, a)
	if fs := guardFindings(t, f, a, 2025, FindingOpen); len(fs) != 1 || fs[0].Variant != "removed" {
		t.Fatalf("removed %+v", fs)
	}

	// Opened again: no baseline, no open R110.
	setStatus(t, f, a, 2025, StatusOpen)
	mustGuard(t, f, a)
	if fs := guardFindings(t, f, a, 2025, FindingOpen); len(fs) != 0 {
		t.Fatalf("open year keeps %+v", fs)
	}
	var n int
	if err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM tax_filed_snapshots`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("snapshots %d %v", n, err)
	}
}

// A private booking behind a shared item: the baseline and the finding stay private to its owner;
// the spouse never sees them.
func TestFiledGuardPrivateBooking(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	ev := &fakeFiled{}
	f.svc.WithFiledEvidence(ev)
	booking, doc := uuid.New(), uuid.New()
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Label: "private", Fields: map[string]string{"amount": "-10.00"}})
	ev.set(filedDocument, FiledRecord{ID: doc, OwnerID: a.UserID, Label: "Rechnung", Fields: map[string]string{"total": "10.00"}})
	seedItem(t, f, a, 2025, scope.Household, filedTransaction, booking)
	seedItem(t, f, a, 2025, scope.Household, filedDocument, doc)
	setStatus(t, f, a, 2025, StatusAssessed)
	if st := mustGuard(t, f, b); st.Baselined != 0 {
		t.Fatalf("spouse baselined a private record: %+v", st)
	}
	if st := mustGuard(t, f, a); st.Baselined != 2 {
		t.Fatalf("owner baseline: %+v", st)
	}
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Label: "private", Fields: map[string]string{"amount": "-12.00"}})
	ev.set(filedDocument, FiledRecord{ID: doc, OwnerID: a.UserID, Label: "Rechnung", Fields: map[string]string{"total": "12.00"}})
	if st := mustGuard(t, f, a); st.Open != 2 {
		t.Fatalf("owner findings: %+v", st)
	}
	for _, x := range guardFindings(t, f, a, 2025, FindingOpen) {
		if x.Visibility != scope.Private {
			t.Fatalf("finding about a private record is %s", x.Visibility)
		}
	}
	mustGuard(t, f, b)
	if fs := guardFindings(t, f, b, 2025, FindingOpen); len(fs) != 0 {
		t.Fatalf("spouse sees %+v", fs)
	}
}

func TestFiledGuardHandlerQueues(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	h := &FiledGuardHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	ctx := context.Background()
	ev := events.Event{Kind: evFinanceCategorized, OwnerID: a.UserID, HouseholdID: a.HouseholdID}
	if err := h.HandleEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if n := guardJobs(f.jobs); n != 0 {
		t.Fatalf("queued without a filed year: %d", n)
	}
	setStatus(t, f, a, 2025, StatusFiled)
	for _, kind := range []string{evFinanceCategorized, evDocumentUpdated, KindYearUpdated, "finance.transaction_imported"} {
		ev.Kind = kind
		if err := h.HandleEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	// A year change queues both members (each clears their own private baseline).
	if n := guardJobs(f.jobs); n != 4 {
		t.Fatalf("queued %d, want 4 (imports are not followed; a year change runs both members)", n)
	}
	users := map[uuid.UUID]bool{}
	f.jobs.mu.Lock()
	for _, x := range f.jobs.args {
		if g, ok := x.(FiledGuardArgs); ok {
			users[g.UserID] = true
		}
	}
	f.jobs.mu.Unlock()
	if !users[a.UserID] || !users[f.hh.B.UserID] {
		t.Fatalf("guard runs for %v", users)
	}
}

// Regression (review of §9.56): a household baseline of a record its owner later makes private
// gives a finding private to the owner, never a shared one with the record's values; the spouse's
// run leaves it (and the owner's) alone instead of reporting it removed, so runs do not flip.
func TestFiledGuardRecordMadePrivate(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	ev := &fakeFiled{}
	f.svc.WithFiledEvidence(ev)
	booking := uuid.New()
	fields := map[string]string{"date": "2025-03-02", "amount": "-249.00", "category": "health.therapy"}
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Shared: true, Label: "Dr Psych -249.00", Fields: fields})
	seedItem(t, f, a, 2025, scope.Household, filedTransaction, booking)
	setStatus(t, f, a, 2025, StatusFiled)
	if st := mustGuard(t, f, b); st.Baselined != 1 {
		t.Fatalf("baseline %+v", st)
	}
	changed := maps.Clone(fields)
	changed["amount"] = "-300.00"
	ev.set(filedTransaction, FiledRecord{ID: booking, OwnerID: a.UserID, Shared: false, Label: "Dr Psych -300.00", Fields: changed})
	for range 3 {
		mustGuard(t, f, a)
		if st := mustGuard(t, f, b); st.Open != 0 || st.Resolved != 0 {
			t.Fatalf("spouse run flips: %+v", st)
		}
	}
	if fs := guardFindings(t, f, b, 2025, FindingOpen, FindingResolved, FindingDismissed); len(fs) != 0 {
		t.Fatalf("spouse sees %+v", fs)
	}
	fs := guardFindings(t, f, a, 2025, FindingOpen)
	if len(fs) != 1 || fs[0].Visibility != scope.Private || fs[0].Variant == "removed" {
		t.Fatalf("owner findings %+v", fs)
	}
	if st := mustGuard(t, f, a); st.Open != 0 || st.Resolved != 0 {
		t.Fatalf("owner rerun %+v", st)
	}
	// Removed by its owner: the owner's run reports it; the spouse's leaves that finding open.
	ev.drop(filedTransaction, booking)
	mustGuard(t, f, a)
	mustGuard(t, f, b)
	fs = guardFindings(t, f, b, 2025, FindingOpen)
	if len(fs) != 1 || fs[0].Variant != "removed" || fs[0].Params["changes_ru"] != "" {
		t.Fatalf("removed %+v", fs)
	}
}

// Regression (review of §9.56): a year opened again and filed again does not compare the spouse's
// private records with the baseline of the first filing.
func TestFiledGuardRefiledSpouseBaseline(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	ev := &fakeFiled{}
	f.svc.WithFiledEvidence(ev)
	h := &FiledGuardHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	ctx := context.Background()
	doc := uuid.New()
	ev.set(filedDocument, FiledRecord{ID: doc, OwnerID: b.UserID, Label: "Rechnung", Fields: map[string]string{"total": "10.00"}})
	seedItem(t, f, b, 2025, scope.Household, filedDocument, doc)
	setStatus(t, f, a, 2025, StatusFiled)
	if st := mustGuard(t, f, b); st.Baselined != 1 {
		t.Fatalf("baseline %+v", st)
	}
	// A opens the year; the event queues both members, whose runs (while open) drop their baselines.
	setStatus(t, f, a, 2025, StatusOpen)
	if err := h.HandleEvent(ctx, events.Event{Kind: KindYearUpdated, OwnerID: a.UserID, HouseholdID: a.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	f.jobs.mu.Lock()
	var runs []scope.Scope
	for _, x := range f.jobs.args {
		if g, ok := x.(FiledGuardArgs); ok {
			runs = append(runs, g.Scope())
		}
	}
	f.jobs.mu.Unlock()
	for _, s := range runs {
		mustGuard(t, f, s)
	}
	// The correction, then filed again: the new state is the baseline, no finding.
	ev.set(filedDocument, FiledRecord{ID: doc, OwnerID: b.UserID, Label: "Rechnung", Fields: map[string]string{"total": "12.00"}})
	setStatus(t, f, a, 2025, StatusFiled)
	if st := mustGuard(t, f, b); st.Open != 0 || st.Baselined != 1 {
		t.Fatalf("stale baseline after refiling: %+v", st)
	}
}

func TestFiledChangesText(t *testing.T) {
	ru, en := filedChanges(map[string]string{"amount": "-1.00", "split": "", "file": "a"},
		map[string]string{"amount": "-2.00", "split": "x", "file": "a", "date": "2025-01-01"})
	if ru != "сумма -1.00 → -2.00; разбивка; дата — → 2025-01-01" || en != "amount -1.00 → -2.00; split; date — → 2025-01-01" {
		t.Fatalf("%q / %q", ru, en)
	}
	if ru, _ := filedChanges(map[string]string{"a": "1"}, map[string]string{"a": "1"}); ru != "" {
		t.Fatal(ru)
	}
}

func guardJobs(r *recordingInserter) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, a := range r.args {
		if _, ok := a.(FiledGuardArgs); ok {
			n++
		}
	}
	return n
}
