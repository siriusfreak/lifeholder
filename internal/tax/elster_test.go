package tax

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/internal/taxbescheid"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestParseElsterNotice(t *testing.T) {
	id := uuid.New()
	// Provided on Thursday 12.11.2026: received on Monday 16.11. (the fourth day), Einspruch until 16.12.
	n := ParseElsterNotice(id, time.Date(2026, 11, 12, 7, 30, 0, 0, time.UTC),
		"Zum elektronischen Abruf bereitgestellter Bescheid 13/456/78901 EStB 2025 vom 10.11.2026", nil, nil)
	if n.TaxYear != 2025 || n.IssuedOn == nil || !n.IssuedOn.Equal(day(2026, 11, 10)) ||
		!n.Bekanntgabe.Equal(day(2026, 11, 16)) || !n.AppealUntil.Equal(day(2026, 12, 16)) {
		t.Fatalf("notice %+v", n)
	}
	// The fourth day a Saturday: Monday. The mail's day in the household's zone (23:30 UTC = next day in Berlin).
	berlin, _ := time.LoadLocation("Europe/Berlin")
	n = ParseElsterNotice(id, time.Date(2026, 11, 16, 23, 30, 0, 0, time.UTC), "Neue Nachricht", berlin, nil)
	if n.TaxYear != 0 || n.IssuedOn != nil || !n.ProvidedOn.Equal(day(2026, 11, 17)) || !n.Bekanntgabe.Equal(day(2026, 11, 23)) {
		t.Fatalf("weekend %+v", n)
	}
	// A date after the mail is no Bescheid date.
	if n := ParseElsterNotice(id, time.Date(2026, 11, 12, 7, 0, 0, 0, time.UTC), "Bescheid vom 20.11.2026", nil, nil); n.IssuedOn != nil {
		t.Errorf("future date %+v", n)
	}
}

func TestMatchElster(t *testing.T) {
	n := ParseElsterNotice(uuid.New(), time.Date(2026, 11, 12, 7, 0, 0, 0, time.UTC), "Bescheid EStB 2025 vom 10.11.2026", nil, nil)
	issued := day(2026, 11, 10)
	other := day(2026, 11, 9)
	old := day(2026, 9, 1)
	read := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC) // uploaded the day after the mail
	before := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		own  []TaxNotice
		want bool
	}{
		{"same date and year", []TaxNotice{{ID: uuid.New(), TaxYear: 2025, IssuedOn: &issued, CreatedAt: read}}, true},
		{"other year", []TaxNotice{{ID: uuid.New(), TaxYear: 2024, IssuedOn: &issued, CreatedAt: read}}, false},
		{"other date", []TaxNotice{{ID: uuid.New(), TaxYear: 2025, IssuedOn: &other, CreatedAt: read}}, false},
		{"uploaded before the mail", []TaxNotice{{ID: uuid.New(), TaxYear: 2025, IssuedOn: &issued, CreatedAt: before}}, false},
		{"none", nil, false},
	}
	for _, tc := range cases {
		ns := []ElsterNotice{n}
		matchElster(ns, tc.own, nil)
		if (ns[0].NoticeID != nil) != tc.want {
			t.Errorf("%s: %v", tc.name, ns[0].NoticeID)
		}
	}
	// Without a date in the subject: any own notice up to three weeks before the mail.
	bare := []ElsterNotice{ParseElsterNotice(uuid.New(), time.Date(2026, 11, 12, 7, 0, 0, 0, time.UTC), "Neuer Bescheid", nil, nil)}
	matchElster(bare, []TaxNotice{{ID: uuid.New(), TaxYear: 2025, IssuedOn: &old, CreatedAt: read}}, nil)
	if bare[0].NoticeID != nil {
		t.Error("matched a notice two months older")
	}
	matchElster(bare, []TaxNotice{{ID: uuid.New(), TaxYear: 2025, IssuedOn: &other, CreatedAt: read}}, nil)
	if bare[0].NoticeID == nil {
		t.Error("no match within the window")
	}
}

// Regression (review): a generic mail must not match a Bescheid uploaded before it (an older
// one), and two mails with one upload close one to-do, not both.
func TestMatchElsterOneToOne(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	// ESt 2024 dated 02.11., uploaded 05.11.; a new generic mail on 20.11. announces another Bescheid.
	issued24 := day(2026, 11, 2)
	old := TaxNotice{ID: uuid.New(), TaxYear: 2024, IssuedOn: &issued24, CreatedAt: time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC)}
	ns := []ElsterNotice{ParseElsterNotice(uuid.New(), time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC), "Neue Nachricht in Ihrem Postfach", berlin, nil)}
	matchElster(ns, []TaxNotice{old}, berlin)
	if ns[0].NoticeID != nil {
		t.Fatalf("matched the older upload: %v", ns[0].NoticeID)
	}
	// Two mails the same day, one Bescheid uploaded after them: exactly one is matched.
	issued := day(2026, 11, 18)
	fresh := TaxNotice{ID: uuid.New(), TaxYear: 2025, IssuedOn: &issued, CreatedAt: time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	ns = []ElsterNotice{
		ParseElsterNotice(uuid.New(), time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC), "Neue Nachricht", berlin, nil),
		ParseElsterNotice(uuid.New(), time.Date(2026, 11, 20, 7, 5, 0, 0, time.UTC), "Neue Nachricht", berlin, nil),
	}
	matchElster(ns, []TaxNotice{old, fresh}, berlin)
	matched := 0
	for _, n := range ns {
		if n.NoticeID != nil {
			matched++
			if *n.NoticeID != fresh.ID {
				t.Errorf("matched %v", *n.NoticeID)
			}
		}
	}
	if matched != 1 {
		t.Fatalf("matched %d mails, want 1", matched)
	}
	// A mail naming the year takes its Bescheid first, even when a generic one came earlier.
	ns = []ElsterNotice{
		ParseElsterNotice(uuid.New(), time.Date(2026, 11, 19, 7, 0, 0, 0, time.UTC), "Neue Nachricht", berlin, nil),
		ParseElsterNotice(uuid.New(), time.Date(2026, 11, 20, 7, 0, 0, 0, time.UTC), "Bescheid EStB 2025", berlin, nil),
	}
	matchElster(ns, []TaxNotice{fresh}, berlin)
	if ns[0].NoticeID != nil || ns[1].NoticeID == nil {
		t.Fatalf("specific first: %v %v", ns[0].NoticeID, ns[1].NoticeID)
	}
}

type fakeElsterMail struct {
	items map[uuid.UUID][]mailport.ElsterNoticeItem
}

func (f *fakeElsterMail) ElsterNotices(_ context.Context, s scope.Scope, _ time.Time) ([]mailport.ElsterNoticeItem, error) {
	return f.items[s.UserID], nil
}

type closingTasks struct {
	*fakeTasks
	closed []string
}

func (c *closingTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	if _, ok := c.tasks[key]; !ok {
		return false, nil
	}
	c.closed = append(c.closed, key)
	return true, nil
}

var _ tasksport.Closer = (*closingTasks)(nil)

// An ELSTER notice mail becomes the owner's private to-do due on the Bekanntgabe; the spouse gets
// nothing; once the Bescheid is a parsed notice the to-do is closed, and the checks view lists the
// mail for its owner only.
func TestRefreshElster(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mailID := uuid.New()
	mail := &fakeElsterMail{items: map[uuid.UUID][]mailport.ElsterNoticeItem{a.UserID: {{EmailID: mailID,
		ReceivedAt: time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC),
		Subject:    "Zum elektronischen Abruf bereitgestellter Bescheid 13/456/78901 EStB 2025 vom 17.11.2026"}}}}
	tk := &closingTasks{fakeTasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}}}
	f.svc.WithBescheid(BescheidDeps{Tasks: tk}).WithElster(mail, time.UTC)

	st, err := f.svc.RefreshElster(ctx, a)
	if err != nil || st.Created != 1 {
		t.Fatalf("stats %+v %v", st, err)
	}
	key := "tax.elster:" + mailID.String()
	task := tk.tasks[key]
	// 18.11. + 4 = Sunday 22.11. → Monday 23.11.; Einspruch until 23.12.
	if task.Visibility != scope.Private || tk.owner[key] != a.UserID || task.Due == nil || !task.Due.Equal(day(2026, 11, 23)) ||
		!strings.Contains(task.Notes, "23.12.2026") || !strings.Contains(task.Title, "2025") {
		t.Fatalf("task %+v", task)
	}
	if st, _ := f.svc.RefreshElster(ctx, a); st.Created != 0 {
		t.Errorf("second run created %d", st.Created)
	}
	if st, err := f.svc.RefreshElster(ctx, b); err != nil || st.Notices != 0 || len(tk.tasks) != 1 {
		t.Fatalf("spouse %+v %v", st, err)
	}
	chA, err := f.svc.SmallChecks(ctx, a, 2026)
	if err != nil || len(chA.Elster) != 1 || chA.Elster[0].NoticeID != nil {
		t.Fatalf("checks A %+v %v", chA.Elster, err)
	}
	if chB, _ := f.svc.SmallChecks(ctx, b, 2026); len(chB.Elster) != 0 {
		t.Fatalf("checks B %+v", chB.Elster)
	}

	// The owner uploads the Bescheid: the notice refresh parses it and closes the to-do.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		doc, err := newDocumentRow(ctx, tx, a, scope.Private)
		if err != nil {
			return err
		}
		p, _ := ParseNotice(strings.Replace(sampleBescheid, "Datum: 12.05.2026", "Datum: 17.11.2026", 1), nil)
		_, err = taxbescheid.Store{}.Upsert(ctx, tx, a, NoticeFromParsed(doc, "Bescheid", scope.Private, p, nil))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	st, err = f.svc.RefreshElster(ctx, a)
	if err != nil || st.Closed != 1 || len(tk.closed) != 1 || tk.closed[0] != key {
		t.Fatalf("close %+v %v %v", st, err, tk.closed)
	}
	if ch, _ := f.svc.SmallChecks(ctx, a, 2026); len(ch.Elster) != 1 || ch.Elster[0].NoticeID == nil {
		t.Fatalf("matched %+v", ch.Elster)
	}
}
