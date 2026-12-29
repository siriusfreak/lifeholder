package tasks

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeDocs answers like the adapter: the caller's own documents only.
type fakeDocs struct {
	mu   sync.Mutex
	docs map[uuid.UUID][]DeadlineDocument // by owner
}

func (f *fakeDocs) OwnDeadlineDocuments(_ context.Context, s scope.Scope) ([]DeadlineDocument, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]DeadlineDocument(nil), f.docs[s.UserID]...), nil
}

func (f *fakeDocs) set(owner uuid.UUID, docs ...DeadlineDocument) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.docs[owner] = docs
}

func docTasks(t *testing.T, f *fixture, s scope.Scope) []Task {
	t.Helper()
	var out []Task
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT `+taskColumns+` FROM tasks WHERE source_kind = 'document' ORDER BY dedupe_key`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSyncDocumentsIdempotentAndPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	bescheid := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, DocType: "tax_notice", Title: "Einkommensteuerbescheid 2025",
		Date: day("2026-11-19"), Text: "Einspruch", CreatedAt: t0}
	letter := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, DocType: "contract", Title: "Mietvertrag Nachtrag",
		Deadline: day("2026-12-15"), ActionRequired: "Unterschrieben zurücksenden", CreatedAt: t0}
	docs.set(a.UserID, bescheid, letter)

	for range 2 {
		if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	mine := docTasks(t, f, a)
	if len(mine) != 2 {
		t.Fatalf("A's document tasks = %+v", mine)
	}
	appeal, deadline := mine[0], mine[1]
	if !strings.HasPrefix(appeal.DedupeKey, keyDocAppeal) || appeal.Visibility != scope.Private || appeal.Due.Format(time.DateOnly) != "2026-12-23" ||
		appeal.Origin != OriginModule || appeal.SourceID != bescheid.ID {
		t.Errorf("appeal = %+v", appeal)
	}
	if deadline.Visibility != scope.Household || deadline.Title != "Unterschrieben zurücksenden" {
		t.Errorf("deadline = %+v", deadline)
	}
	// The spouse sees the shared one only; their own sync creates nothing from A's documents.
	if _, err := f.svc.SyncDocuments(ctx, b); err != nil {
		t.Fatal(err)
	}
	if theirs := docTasks(t, f, b); len(theirs) != 1 || theirs[0].ID != deadline.ID {
		t.Errorf("B sees %+v", theirs)
	}

	// The deadline moves and the letter goes private: the open to-do follows.
	letter.Deadline, letter.Visibility = day("2026-12-20"), scope.Private
	docs.set(a.UserID, bescheid, letter)
	res, err := f.svc.SyncDocuments(ctx, a)
	if err != nil || res.Updated != 1 || res.Created != 0 {
		t.Fatalf("resync = %+v %v", res, err)
	}
	if got, _ := f.svc.Get(ctx, a, deadline.ID); got.Due.Format(time.DateOnly) != "2026-12-20" || got.Visibility != scope.Private {
		t.Errorf("moved = %+v", got)
	}
	if theirs := docTasks(t, f, b); len(theirs) != 0 {
		t.Errorf("B still sees %+v", theirs)
	}

	// Deleted by the owner: never comes back. Dismissed: stays dismissed.
	if err := f.svc.Delete(ctx, a, appeal.ID); err != nil {
		t.Fatal(err)
	}
	dismissed := StatusDismissed
	if _, err := f.svc.Update(ctx, a, deadline.ID, Patch{Status: &dismissed}); err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.SyncDocuments(ctx, a); err != nil || res.Created != 0 || res.Updated != 0 {
		t.Fatalf("after delete = %+v %v", res, err)
	}
	if got := docTasks(t, f, a); len(got) != 1 || got[0].Status != StatusDismissed {
		t.Errorf("after delete/dismiss = %+v", got)
	}
}

func TestSyncDismissesForDeletedDocument(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	d := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Title: "Brief", ActionRequired: "Anrufen", Date: day("2026-11-18"), CreatedAt: t0}
	docs.set(a.UserID, d)
	if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
		t.Fatal(err)
	}
	docs.set(a.UserID)
	res, err := f.svc.SyncDocuments(ctx, a)
	if err != nil || res.Dismissed != 1 {
		t.Fatalf("res = %+v %v", res, err)
	}
	// Derived: a deleted document's open to-do is dismissed in the documents transaction.
	docs.set(a.UserID, DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, Title: "Brief 2", ActionRequired: "Zahlen",
		Date: day("2026-11-18"), CreatedAt: t0})
	if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	for _, x := range docTasks(t, f, a) {
		if x.Status == StatusOpen {
			id = x.SourceID
		}
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := (DocumentDerived{}).SetSubjectVisibility(ctx, tx, "document", id, scope.Private); err != nil {
			return err
		}
		return DocumentDerived{}.DeleteSubject(ctx, tx, "document", id)
	}); err != nil {
		t.Fatal(err)
	}
	for _, x := range docTasks(t, f, a) {
		if x.Status == StatusOpen || (x.SourceID == id && x.Visibility != scope.Private) {
			t.Errorf("still open or shared: %+v", x)
		}
	}
	if got := docTasks(t, f, f.hh.B); len(got) != 0 {
		t.Errorf("spouse sees %+v", got)
	}
}

func TestSnoozeEscalateRecur(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	task, _, err := f.svc.Create(ctx, a, NewTask{Title: "Vorauszahlung", Due: day("2026-12-10"), Recurrence: RecurQuarterly,
		Visibility: scope.Household, Origin: OriginUser, DedupeKey: "vz"})
	if err != nil || task.SeriesID != task.ID {
		t.Fatalf("create = %+v %v", task, err)
	}
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Recurrence: RecurYearly, Origin: OriginUser}); err == nil {
		t.Error("recurring without due accepted")
	}

	// Snooze hides it from the open list (not from the deadlines list).
	until := *day("2026-11-25")
	if _, err := f.svc.Update(ctx, a, task.ID, Patch{SnoozedUntil: &until}); err != nil {
		t.Fatal(err)
	}
	if open, _ := f.svc.List(ctx, a, ListFilter{Open: true}); len(open) != 0 {
		t.Errorf("snoozed task listed: %+v", open)
	}
	items, _, err := f.svc.Deadlines(ctx, a, 0)
	if err != nil || len(items) != 1 || items[0].Task == nil || !items[0].Task.Snoozed(t0) {
		t.Fatalf("deadlines = %+v %v", items, err)
	}
	if _, err := f.svc.Update(ctx, a, task.ID, Patch{ClearSnooze: true}); err != nil {
		t.Fatal(err)
	}

	// Escalate (the spouse may, the task is shared); escalated tasks come first.
	high := PriorityHigh
	got, err := f.svc.Update(ctx, b, task.ID, Patch{Priority: &high})
	if err != nil || got.Priority != PriorityHigh || got.EscalatedAt == nil {
		t.Fatalf("escalate = %+v %v", got, err)
	}
	normal := PriorityNormal
	if got, _ := f.svc.Update(ctx, a, task.ID, Patch{Priority: &normal}); got.EscalatedAt != nil {
		t.Errorf("de-escalate kept escalated_at")
	}

	// Done → the next quarter's occurrence; done/reopen/done does not make a second one.
	done, open := StatusDone, StatusOpen
	for _, st := range []*Status{&done, &open, &done} {
		if _, err := f.svc.Update(ctx, a, task.ID, Patch{Status: st}); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.svc.List(ctx, a, ListFilter{Open: true})
	if err != nil || len(list) != 1 || list[0].Due.Format(time.DateOnly) != "2027-03-10" || list[0].SeriesID != task.ID ||
		list[0].Recurrence != RecurQuarterly || list[0].Visibility != scope.Household || list[0].DedupeKey != "vz#2027-03-10" {
		t.Fatalf("next = %+v %v", list, err)
	}
}

type fakeUpcoming struct{ items []Upcoming }

func (f fakeUpcoming) Upcoming(_ context.Context, s scope.Scope, _, _ time.Time) ([]Upcoming, error) {
	var out []Upcoming
	for _, u := range f.items {
		if u.OwnerID == s.UserID || u.Visibility == scope.Household {
			out = append(out, u)
		}
	}
	return out, nil
}

func TestDeadlinesMergeAndCover(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	sub, year := uuid.New(), uuid.New()
	f.svc.upcoming = []UpcomingSource{fakeUpcoming{items: []Upcoming{
		{Category: CatSubscription, Kind: "cancel_by", Label: "Fitness", Due: *day("2026-12-31"), SourceKind: "subscription", SourceID: sub,
			OwnerID: a.UserID, Visibility: scope.Private},
		{Category: CatTax, Kind: "voluntary", Due: *day("2026-12-31"), Year: 2022, OwnerID: a.UserID, Visibility: scope.Household},
		{Category: CatTax, Kind: "filing", Due: *day("2027-08-02"), Year: 2026, OwnerID: a.UserID, Visibility: scope.Household},
		{Category: CatSubscription, Kind: "cancel_by", Label: "Strom", Due: *day("2027-01-15"), SourceKind: "subscription",
			SourceID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Household},
	}}}
	// The voluntary return already is a task (the rule made it from tax.deadline_upcoming).
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "Antragsveranlagung 2022", Due: day("2026-12-31"), SourceKind: "tax_year",
		SourceID: year, Origin: OriginAction, DedupeKey: "tax:voluntary:2022"}); err != nil {
		t.Fatal(err)
	}
	// An invoice to-do of finance, an undated private one and a plain household chore.
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "Rechnung zahlen", Due: day("2026-11-18"), SourceKind: "mail_extraction",
		SourceID: uuid.New(), Origin: OriginModule}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "Müll", Origin: OriginUser, Visibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	items, today, err := f.svc.Deadlines(ctx, a, 0)
	if err != nil || today.Format(time.DateOnly) != "2026-11-20" {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, string(it.Category)+"/"+it.Kind+"/"+it.Due.Format(time.DateOnly))
	}
	want := "invoice/task/2026-11-18 tax/task/2026-12-31 subscription/cancel_by/2026-12-31 subscription/cancel_by/2027-01-15"
	if strings.Join(got, " ") != want {
		t.Errorf("A deadlines = %v\nwant %s", got, want)
	}
	// The spouse: no private tasks, no private subscription; the household's upcoming ones.
	items, _, err = f.svc.Deadlines(ctx, b, 400)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, it := range items {
		got = append(got, string(it.Category)+"/"+it.Kind+"/"+it.Due.Format(time.DateOnly))
	}
	if strings.Join(got, " ") != "tax/voluntary/2026-12-31 subscription/cancel_by/2027-01-15 tax/filing/2027-08-02" {
		t.Errorf("B deadlines = %v", got)
	}
	if _, _, err := f.svc.Deadlines(ctx, a, 401); err == nil {
		t.Error("horizon 401 accepted")
	}
}

// The tax module's Einspruch to-do of a Steuerbescheid (tax.einspruch:<document>, §9.37) follows
// its document like the doc.* to-dos: made private with it, dismissed when it is deleted.
func TestDocumentDerivedEinspruchTask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	doc := uuid.New()
	id, created, err := f.svc.CreateTask(ctx, a, port.NewTask{Title: "Einspruch", Notes: "erklärt 2.140,00 €",
		Due: day("2026-12-07"), SourceKind: SourceDocument, SourceID: doc, DedupeKey: "tax.einspruch:" + doc.String(),
		Visibility: scope.Household})
	if err != nil || !created {
		t.Fatalf("create %v %v", created, err)
	}
	if got := docTasks(t, f, b); len(got) != 1 {
		t.Fatalf("spouse should see the shared to-do: %+v", got)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, SourceDocument, doc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if got := docTasks(t, f, b); len(got) != 0 {
		t.Errorf("spouse still sees the Einspruch to-do of a private document: %+v", got)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.DeleteSubject(ctx, tx, SourceDocument, doc)
	}); err != nil {
		t.Fatal(err)
	}
	for _, x := range docTasks(t, f, a) {
		if x.ID == id && x.Status != StatusDismissed {
			t.Errorf("Einspruch to-do of a deleted document: %+v", x)
		}
	}
}

// TestSyncActionOfOldMail: a re-ingest dated every document today. A to-do for an old trip (no
// document date, the mail is months old) is not made once the arrival day is known, and the one an
// earlier run made is dismissed; a recent document's to-do stays (audit 2026-11).
func TestSyncActionOfOldMail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	trip := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Source: "gmail", Title: "Flugbestätigung",
		ActionRequired: "Online einchecken", CreatedAt: t0}
	recent := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Source: "gmail", Title: "Konzertticket",
		ActionRequired: "Ticket ausdrucken", CreatedAt: t0}
	// Before the fix: the arrival day was unknown, so both to-dos were made.
	docs.set(a.UserID, trip, recent)
	if res, err := f.svc.SyncDocuments(ctx, a); err != nil || res.Created != 2 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	old, fresh := t0.AddDate(0, 0, -200), t0.AddDate(0, 0, -3)
	trip.ReceivedAt, recent.ReceivedAt = &old, &fresh
	docs.set(a.UserID, trip, recent)
	res, err := f.svc.SyncDocuments(ctx, a)
	if err != nil || res.Dismissed != 1 || res.Created != 0 {
		t.Fatalf("second run: %+v %v", res, err)
	}
	for _, x := range docTasks(t, f, a) {
		if open := x.Status == StatusOpen; open != (x.SourceID == recent.ID) {
			t.Errorf("task %q status %s", x.Title, x.Status)
		}
	}
	// A fresh member never gets the old one.
	if p := planDocument(trip, *day("2026-11-20"), "ru", defaultLaw); len(p) != 0 {
		t.Errorf("old mail planned: %+v", p)
	}
}
