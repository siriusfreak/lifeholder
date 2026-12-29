package tasks

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Regression tests for the review of the deadlines track.

func syncAt(t *testing.T, f *fixture, s scope.Scope, now string) SyncResult {
	t.Helper()
	f.svc.clock = clock.NewFake(*day(now))
	res, err := f.svc.SyncDocuments(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func taskByKey(t *testing.T, f *fixture, s scope.Scope, prefix string) Task {
	t.Helper()
	for _, x := range docTasks(t, f, s) {
		if strings.HasPrefix(x.DedupeKey, prefix) {
			return x
		}
	}
	t.Fatalf("no task %s", prefix)
	return Task{}
}

// A person's edits (private, another due day) survive the daily sync; a document gone private
// still takes an edited to-do private, and an unedited one follows the document both ways.
func TestSyncKeepsPersonEdits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	letter := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, DocType: "contract", Title: "Nachtrag",
		Deadline: day("2026-12-15"), ActionRequired: "Unterschrieben zurücksenden", CreatedAt: t0}
	docs.set(a.UserID, letter)
	syncAt(t, f, a, "2026-11-20")
	task := taskByKey(t, f, a, keyDocDeadline)

	private := scope.Private
	if _, err := f.svc.Update(ctx, a, task.ID, Patch{Visibility: &private, Due: day("2027-01-10")}); err != nil {
		t.Fatal(err)
	}
	if res := syncAt(t, f, a, "2026-11-21"); res.Updated != 0 {
		t.Errorf("sync touched an edited task: %+v", res)
	}
	got, _ := f.svc.Get(ctx, a, task.ID)
	if got.Visibility != scope.Private || got.Due.Format(time.DateOnly) != "2027-01-10" || got.EditedAt == nil {
		t.Errorf("edit reverted: %+v", got)
	}
	if theirs := docTasks(t, f, b); len(theirs) != 0 {
		t.Errorf("sync re-shared it: %+v", theirs)
	}

	// Unedited: follows the document private → shared.
	other := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Title: "Brief", Deadline: day("2026-12-01"),
		ActionRequired: "Anrufen", CreatedAt: t0}
	docs.set(a.UserID, letter, other)
	syncAt(t, f, a, "2026-11-21")
	other.Visibility = scope.Household
	docs.set(a.UserID, letter, other)
	syncAt(t, f, a, "2026-11-22")
	if theirs := docTasks(t, f, b); len(theirs) != 1 || theirs[0].SourceID != other.ID {
		t.Errorf("unedited task did not follow the document: %+v", theirs)
	}
	// Status changes (done, snooze) are no edits.
	until := *day("2026-11-25")
	if got, _ := f.svc.Update(ctx, a, firstTask(t, f, b).ID, Patch{SnoozedUntil: &until}); got.EditedAt != nil {
		t.Errorf("snooze counted as an edit")
	}
}

func firstTask(t *testing.T, f *fixture, s scope.Scope) Task {
	t.Helper()
	got := docTasks(t, f, s)
	if len(got) == 0 {
		t.Fatal("no tasks")
	}
	return got[0]
}

// The appeal to-do created early is escalated once a week or less is left.
func TestSyncEscalatesAppealInLastWeek(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	// Posted Thu 19.11.2026 → Bekanntgabe Mon 23.11. → Einspruch by Wed 23.12.2026.
	docs.set(a.UserID, DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, DocType: "tax_notice",
		Title: "Einkommensteuerbescheid 2025", Date: day("2026-11-19"), Text: "Einspruch", CreatedAt: t0})
	syncAt(t, f, a, "2026-11-23")
	if got := taskByKey(t, f, a, keyDocAppeal); got.Priority != PriorityNormal || got.Due.Format(time.DateOnly) != "2026-12-23" {
		t.Fatalf("appeal = %+v", got)
	}
	syncAt(t, f, a, "2026-12-10")
	if got := taskByKey(t, f, a, keyDocAppeal); got.Priority != PriorityNormal {
		t.Errorf("escalated too early: %+v", got)
	}
	if res := syncAt(t, f, a, "2026-12-16"); res.Updated != 1 {
		t.Errorf("res = %+v", res)
	}
	if got := taskByKey(t, f, a, keyDocAppeal); got.Priority != PriorityHigh || got.EscalatedAt == nil {
		t.Errorf("not escalated in the last week: %+v", got)
	}
}

// An action without a deadline stays open after its document leaves the 45-day window.
func TestSyncKeepsOpenActionAfterWindow(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	docs.set(a.UserID, DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Title: "Brief", ActionRequired: "Nachweis senden",
		Date: day("2026-10-01"), CreatedAt: t0})
	if res := syncAt(t, f, a, "2026-11-01"); res.Created != 1 {
		t.Fatalf("res = %+v", res)
	}
	if res := syncAt(t, f, a, "2026-12-20"); res.Dismissed != 0 {
		t.Errorf("open action dismissed after the window: %+v", res)
	}
	if got := taskByKey(t, f, a, keyDocAction); got.Status != StatusOpen {
		t.Errorf("action = %+v", got)
	}
}

type captureInserter struct{ args []river.JobArgs }

func (c *captureInserter) InsertTx(_ context.Context, _ pgx.Tx, a river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	c.args = append(c.args, a)
	return &rivertype.JobInsertResult{}, nil
}

// The spouse ticks off a recurring shared document to-do: the next occurrence is the document
// owner's (made by the owner's sync), so making the document private or deleting it takes it along.
func TestSpouseCompletesRecurringDocumentTask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	doc := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, DocType: "letter", Title: "Jobcenter",
		Deadline: day("2026-12-15"), ActionRequired: "Monatlich Nachweis einreichen", CreatedAt: t0}
	docs.set(a.UserID, doc)
	syncAt(t, f, a, "2026-11-20")
	first := taskByKey(t, f, a, keyDocDeadline)
	if first.Recurrence != RecurMonthly {
		t.Fatalf("first = %+v", first)
	}
	done := StatusDone
	if _, err := f.svc.Update(ctx, b, first.ID, Patch{Status: &done}); err != nil {
		t.Fatal(err)
	}
	for _, x := range docTasks(t, f, b) {
		if x.OwnerID == b.UserID {
			t.Fatalf("spouse owns a document to-do: %+v", x)
		}
	}
	// The completion queues the owner's sync.
	ins := &captureInserter{}
	h := &EventHandler{db: f.db, ins: ins, now: func() time.Time { return t0 }}
	if err := h.HandleEvent(ctx, events.Event{Kind: KindCompleted, SubjectKind: SubjectKind, SubjectID: first.ID,
		OwnerID: b.UserID, HouseholdID: b.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if len(ins.args) != 1 || ins.args[0].(SyncDocumentsArgs).Scope().UserID != a.UserID {
		t.Fatalf("queued = %+v", ins.args)
	}
	// The owner completing it queues nothing (nextOccurrence already ran).
	ins.args = nil
	if err := h.HandleEvent(ctx, events.Event{Kind: KindCompleted, SubjectKind: SubjectKind, SubjectID: first.ID,
		OwnerID: a.UserID, HouseholdID: a.HouseholdID}); err != nil || len(ins.args) != 0 {
		t.Fatalf("owner completion queued %+v %v", ins.args, err)
	}

	if res := syncAt(t, f, a, "2026-11-21"); res.Created != 1 {
		t.Fatalf("carry = %+v", res)
	}
	if res := syncAt(t, f, a, "2026-11-21"); res.Created != 0 {
		t.Fatalf("carry not idempotent: %+v", res)
	}
	var next Task
	for _, x := range docTasks(t, f, a) {
		if x.Status == StatusOpen {
			next = x
		}
	}
	if next.OwnerID != a.UserID || next.Visibility != scope.Household || next.Due.Format(time.DateOnly) != "2027-01-15" ||
		next.SeriesID != first.SeriesID {
		t.Fatalf("next = %+v", next)
	}
	// The owner makes the document private: the spouse no longer sees any open to-do of it.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", doc.ID, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	for _, x := range docTasks(t, f, b) {
		if x.Status == StatusOpen {
			t.Errorf("spouse still sees %+v", x)
		}
	}
}

// Series count from their nominal day: a holiday shift and a short month do not drift them.
func TestRecurrenceDoesNotDrift(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	done := StatusDone
	complete := func(id uuid.UUID) Task {
		t.Helper()
		if _, err := f.svc.Update(ctx, a, id, Patch{Status: &done}); err != nil {
			t.Fatal(err)
		}
		open, err := f.svc.List(ctx, a, ListFilter{Open: true, Snoozed: true})
		if err != nil || len(open) != 1 {
			t.Fatalf("open = %+v %v", open, err)
		}
		return open[0]
	}
	// Vorauszahlung 10.06.2029 is a Sunday → 11.06.; the next is 10.09.2029 (Mon), then 10.12.
	vz, _, err := f.svc.Create(ctx, a, NewTask{Title: "Vorauszahlung", Due: day("2029-06-11"), RecurAnchor: day("2029-06-10"),
		Recurrence: RecurQuarterly, Origin: OriginModule, SourceKind: "document", SourceID: uuid.New(), DedupeKey: "doc.prepay:x"})
	if err != nil {
		t.Fatal(err)
	}
	n := complete(vz.ID)
	if n.Due.Format(time.DateOnly) != "2029-09-10" {
		t.Errorf("next = %v", n.Due)
	}
	if n = complete(n.ID); n.Due.Format(time.DateOnly) != "2029-12-10" {
		t.Errorf("next = %v", n.Due)
	}
	if err := f.svc.Delete(ctx, a, n.ID); err != nil {
		t.Fatal(err)
	}
	// A person's monthly reminder on the 31st: 28.02., then 31.03. (no weekend shift for it).
	m, _, err := f.svc.Create(ctx, a, NewTask{Title: "Miete", Due: day("2027-01-31"), Recurrence: RecurMonthly, Origin: OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	n = complete(m.ID)
	if n.Due.Format(time.DateOnly) != "2027-02-28" {
		t.Errorf("feb = %v", n.Due)
	}
	if n = complete(n.ID); n.Due.Format(time.DateOnly) != "2027-03-31" {
		t.Errorf("mar = %v", n.Due)
	}
	// Moving the due day by hand moves the anchor.
	if got, err := f.svc.Update(ctx, a, n.ID, Patch{Due: day("2027-04-15")}); err != nil || got.RecurAnchor.Format(time.DateOnly) != "2027-04-15" {
		t.Fatalf("moved = %+v %v", got, err)
	}
}

// A deadline whose to-do was done (or dismissed) does not come back to the list as upcoming.
func TestDeadlinesClosedTaskCovers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	sub := uuid.New()
	f.svc.upcoming = []UpcomingSource{fakeUpcoming{items: []Upcoming{
		{Category: CatTax, Kind: "voluntary", Due: *day("2026-12-31"), Year: 2022, Visibility: scope.Household},
		{Category: CatSubscription, Kind: "cancel_by", Label: "Fitness", Due: *day("2027-01-15"), SourceKind: "subscription",
			SourceID: sub, OwnerID: a.UserID, Visibility: scope.Household},
	}}}
	vol, _, err := f.svc.Create(ctx, a, NewTask{Title: "Antragsveranlagung 2022", Due: day("2026-12-31"), SourceKind: "tax_year",
		SourceID: uuid.New(), Origin: OriginModule, DedupeKey: "tax:voluntary:2022"})
	if err != nil {
		t.Fatal(err)
	}
	cancel, _, err := f.svc.Create(ctx, a, NewTask{Title: "Fitness kündigen", Due: day("2027-01-15"), SourceKind: "subscription",
		SourceID: sub, Origin: OriginModule, DedupeKey: "sub:cancel"})
	if err != nil {
		t.Fatal(err)
	}
	done, dismissed := StatusDone, StatusDismissed
	if _, err := f.svc.Update(ctx, a, vol.ID, Patch{Status: &done}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, a, cancel.ID, Patch{Status: &dismissed}); err != nil {
		t.Fatal(err)
	}
	items, _, err := f.svc.Deadlines(ctx, a, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 0 {
		t.Errorf("closed deadlines came back: %+v", items)
	}
}

func TestRecurrenceWords(t *testing.T) {
	for in, want := range map[string]Recurrence{
		"Nachweis jährlich einreichen":              RecurYearly,
		"Jährlich bis 31.12. melden":                RecurYearly,
		"alljährlich prüfen":                        RecurYearly,
		"Halbjährlich Zählerstand melden":           RecurNone,
		"Die jährlichen Unterlagen einreichen":      RecurNone,
		"Monatliche Rate von 50 € überweisen":       RecurNone,
		"Monatlich Nachweis einreichen":             RecurMonthly,
		"vierteljährlich Umsatzsteuer-Voranmeldung": RecurQuarterly,
		"Подавать показания ежемесячно":             RecurMonthly,
		"Ежегодно продлевать":                       RecurYearly,
		"Pay the annual fee":                        RecurNone,
		"Renew annually.":                           RecurYearly,
	} {
		if got := recurrenceOf(in); got != want {
			t.Errorf("%q = %q, want %q", in, got, want)
		}
	}
}

func TestPrepaymentNoticeDetection(t *testing.T) {
	est := DeadlineDocument{DocType: "tax_notice", Title: "Bescheid für 2025 über Einkommensteuer und Solidaritätszuschlag",
		Date: day("2026-10-15"), Text: "Finanzamt Berlin. Abrechnung: anzurechnen sind Vorauszahlungen 0,00 €. Fällig am 18.11.2026."}
	if isPrepaymentNotice(est) {
		t.Error("an Einkommensteuerbescheid that mentions paid prepayments counts as a Vorauszahlungsbescheid")
	}
	zero := est
	zero.Text = "Die Vorauszahlungen werden ab 2026 auf 0 € festgesetzt. Termine 10.03. 10.06. 10.09. 10.12."
	if isPrepaymentNotice(zero) {
		t.Error("prepayments set to zero count")
	}
	combined := est
	combined.Text = "Festsetzung der Vorauszahlungen: Fällig 10.03.2027 1.200 €, 10.06.2027 1.200 €, 10.09.2027, 10.12.2027"
	if ys, ok := PrepaymentYears(combined); !ok || len(ys) != 1 || ys[0] != 2027 {
		t.Errorf("combined notice = %v %v", ys, ok)
	}
}

// An upcoming deadline without an owner (a tax year) is the household's: is_mine, not the partner's.
func TestHTTPDeadlineWithoutOwnerIsShared(t *testing.T) {
	uc := &fakeUseCases{items: []DeadlineItem{
		{Key: "tax:voluntary:2022:2026-12-31", Category: CatTax, Kind: "voluntary", Due: day("2026-12-31"), Year: 2022,
			Upcoming: &Upcoming{Category: CatTax, Kind: "voluntary", Visibility: scope.Household}},
	}}
	rec := do(t, newHTTP(uc, me), "GET", "/api/tasks/deadlines", "")
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `"is_mine":true`) {
		t.Fatalf("deadlines %d: %s", rec.Code, body)
	}
}

// A member's private to-do for a shared tax deadline covers it in their own list, but the
// household list (the shared calendar feed) still carries the deadline; a household task covers it.
func TestHouseholdDeadlinesIgnorePrivateCover(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.svc.upcoming = []UpcomingSource{fakeUpcoming{items: []Upcoming{
		{Category: CatTax, Kind: "filing", Due: *day("2026-12-31"), Year: 2025, Visibility: scope.Household},
		{Category: CatSubscription, Kind: "cancel_by", Label: "Fitness", Due: *day("2027-01-15"), SourceKind: "subscription",
			SourceID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private},
	}}}
	// The tax.deadline_upcoming rule made a private to-do.
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "Steuererklärung 2025", Due: day("2026-12-31"), SourceKind: "tax_year",
		SourceID: uuid.New(), Origin: OriginAction, DedupeKey: "tax:filing:2025"}); err != nil {
		t.Fatal(err)
	}
	keys := func(items []DeadlineItem) string {
		var out []string
		for _, it := range items {
			out = append(out, string(it.Category)+"/"+it.Kind)
		}
		return strings.Join(out, " ")
	}
	mine, _, err := f.svc.Deadlines(ctx, a, 0)
	if err != nil || keys(mine) != "tax/task subscription/cancel_by" {
		t.Fatalf("A deadlines = %q %v", keys(mine), err)
	}
	for _, sc := range []scope.Scope{a, b} {
		hh, _, err := f.svc.HouseholdDeadlines(ctx, sc, 0)
		if err != nil || keys(hh) != "tax/filing" {
			t.Errorf("household deadlines = %q %v", keys(hh), err)
		}
	}
	// A household task for it does cover it.
	if _, _, err := f.svc.Create(ctx, b, NewTask{Title: "Steuer gemeinsam", Due: day("2026-12-31"), SourceKind: "tax_year",
		SourceID: uuid.New(), Origin: OriginUser, Visibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	hh, _, err := f.svc.HouseholdDeadlines(ctx, a, 0)
	if err != nil || keys(hh) != "tax/task" {
		t.Errorf("household deadlines with shared task = %q %v", keys(hh), err)
	}
}
