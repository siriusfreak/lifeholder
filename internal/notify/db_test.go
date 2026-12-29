package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- fakes ---

type capturedJob struct {
	args river.JobArgs
	opts *river.InsertOpts
}

type captureJobs struct {
	mu   sync.Mutex
	jobs []capturedJob
}

func (c *captureJobs) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.jobs = append(c.jobs, capturedJob{args, opts})
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (c *captureJobs) InsertManyTx(ctx context.Context, tx pgx.Tx, ps []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	out := make([]*rivertype.JobInsertResult, len(ps))
	for i, p := range ps {
		out[i], _ = c.InsertTx(ctx, tx, p.Args, p.InsertOpts)
	}
	return out, nil
}

// take returns and clears the captured jobs of type T.
func take[T river.JobArgs](c *captureJobs) []T {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []T
	var rest []capturedJob
	for _, j := range c.jobs {
		if a, ok := j.args.(T); ok {
			out = append(out, a)
		} else {
			rest = append(rest, j)
		}
	}
	c.jobs = rest
	return out
}

type sent struct {
	kind   ChannelKind
	target Target
	msg    Message
}

type fakeSender struct {
	mu   sync.Mutex
	sent []sent
	err  error
}

func (f *fakeSender) Send(_ context.Context, k ChannelKind, t Target, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.sent = append(f.sent, sent{k, t, m})
	return nil
}

type fakeDeadlines struct {
	by    map[uuid.UUID][]Deadline
	clock *clock.Fake
}

func (f fakeDeadlines) Deadlines(_ context.Context, s scope.Scope, _ int) ([]Deadline, time.Time, error) {
	return f.by[s.UserID], day(f.clock.Now().In(berlin)), nil
}

func (f fakeDeadlines) HouseholdDeadlines(ctx context.Context, s scope.Scope, h int) ([]Deadline, time.Time, error) {
	ds, today, err := f.Deadlines(ctx, s, h)
	var out []Deadline
	for _, d := range ds {
		if d.Visibility == scope.Household {
			out = append(out, d)
		}
	}
	return out, today, err
}

type fakeSubjects map[uuid.UUID]Subject

func (f fakeSubjects) Subject(_ context.Context, _ scope.Scope, _ string, id uuid.UUID) (Subject, bool, error) {
	s, ok := f[id]
	return s, ok, nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	clock  *clock.Fake
	jobs   *captureJobs
	sender *fakeSender
	dl     fakeDeadlines
	subs   fakeSubjects
	svc    *Service
	outbox *events.Outbox
}

// Monday 23 Nov 2026, 10:00 Berlin.
var t0 = time.Date(2026, 11, 23, 10, 0, 0, 0, berlin)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": []byte(strings.Repeat("k", 32))}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(t0)
	f := &fixture{db: d, hh: d.SeedHousehold(t), clock: c, jobs: &captureJobs{}, sender: &fakeSender{},
		dl: fakeDeadlines{by: map[uuid.UUID][]Deadline{}, clock: c}, subs: fakeSubjects{}}
	m, err := New(Deps{DB: d, Jobs: f.jobs, Sealer: sealer, Sender: f.sender, Deadlines: f.dl, Subjects: f.subs,
		PublicOrigin: "https://lh.test", Clock: f.clock, Location: berlin, Logger: discard, AllowedHosts: "hooks.example.test"})
	if err != nil {
		t.Fatal(err)
	}
	useTestChannels(t, m)
	f.svc = m.Service()
	cat, err := events.NewCatalog(events.KindSpec{Kind: "task.created", SubjectKind: "task"},
		events.KindSpec{Kind: "tax.deadline_upcoming", SubjectKind: "tax_year"},
		events.KindSpec{Kind: "task.updated", SubjectKind: "task"})
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(cat, &captureJobs{}, f.clock)
	return f
}

func (f *fixture) channel(t *testing.T, s scope.Scope, q *Quiet) Channel {
	t.Helper()
	c, err := f.svc.CreateChannel(context.Background(), s, NewChannel{Kind: KindNtfy, Label: "phone",
		Target: Target{Topic: "secret-topic-" + s.UserID.String()[:8], Token: "tk_secret"}, Quiet: q})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f *fixture) publish(t *testing.T, s scope.Scope, e events.Event) uuid.UUID {
	t.Helper()
	e.ID, e.OwnerID, e.HouseholdID = uuid.New(), s.UserID, s.HouseholdID
	if e.Origin == "" {
		e.Origin = "system"
	}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error { return f.outbox.Publish(context.Background(), tx, e) })
	if err != nil {
		t.Fatal(err)
	}
	return e.ID
}

// sendAll runs every queued send in its recipient's scope.
func (f *fixture) sendAll(t *testing.T) {
	t.Helper()
	for _, a := range take[SendArgs](f.jobs) {
		if err := f.svc.Send(context.Background(), a.Scope(), a.DeliveryID, false); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *fixture) messages() []Message {
	f.sender.mu.Lock()
	defer f.sender.mu.Unlock()
	out := make([]Message, len(f.sender.sent))
	for i, s := range f.sender.sent {
		out[i] = s.msg
	}
	f.sender.sent = nil
	return out
}

func (f *fixture) deliveries(t *testing.T, s scope.Scope) []Delivery {
	t.Helper()
	var out []Delivery
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		out, err = listDeliveries(context.Background(), tx, 100)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func day0(days int) *time.Time {
	d := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days)
	return &d
}

// --- tests ---

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	newChannel := func(ctx context.Context, tx pgx.Tx, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO notify_channels (owner_id, household_id, visibility, kind, label, target_sealed)
			VALUES (lh_user_id(), lh_household_id(), $1, 'ntfy', 'x', 'v1:x') RETURNING id`, string(v)).Scan(&id)
		return id, err
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, id).Scan(&ok)
			return ok, err
		}
	}
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		return newChannel(ctx, tx, v)
	}, read("notify_channels"), dbtest.PrivateOnly())
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO notify_prefs (owner_id, household_id, visibility) VALUES (lh_user_id(), lh_household_id(), $1)
			RETURNING id`, string(v)).Scan(&id)
		return id, err
	}, read("notify_prefs"), dbtest.PrivateOnly())
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		ch, err := newChannel(ctx, tx, scope.Private)
		if err != nil {
			return uuid.Nil, err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO notify_deliveries (owner_id, household_id, visibility, channel_id, dedupe_key, reason)
			VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, 'test') RETURNING id`, string(v), ch, uuid.NewString()).Scan(&id)
		return id, err
	}, read("notify_deliveries"), dbtest.PrivateOnly())
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		h := hashToken(uuid.NewString())
		err := tx.QueryRow(ctx, `INSERT INTO notify_ics_tokens (owner_id, household_id, visibility, feed, token_hash, token_hint)
			VALUES (lh_user_id(), lh_household_id(), $1, 'mine', $2, 'abcd') RETURNING id`, string(v), h).Scan(&id)
		return id, err
	}, read("notify_ics_tokens"), dbtest.PrivateOnly())

	// The system role reads no channel content (the sealed target, the label).
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT target_sealed FROM notify_channels`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("system role read target_sealed: %v", err)
	}
}

func TestChannelTargetSealedAndTestSend(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := f.channel(t, f.hh.A, nil)
	if c.TargetHint != "ntfy.sh · …"+tail("secret-topic-"+f.hh.A.UserID.String()[:8], 3) {
		t.Errorf("hint %q", c.TargetHint)
	}
	var stored string
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT target_sealed FROM notify_channels WHERE id = $1`, c.ID).Scan(&stored)
	})
	if err != nil || !strings.HasPrefix(stored, "v1:k1:") || strings.Contains(stored, "tk_secret") || strings.Contains(stored, "secret-topic") {
		t.Fatalf("stored target %q: %v", stored, err)
	}
	// Moving the sealed target to the spouse's row must not open (AD binds row and owner).
	cb := f.channel(t, f.hh.B, nil)
	cb.sealed = stored
	if err := f.svc.deliver(ctx, cb, Message{}); !errors.Is(err, crypto.ErrOpen) {
		t.Errorf("foreign sealed target opened: %v", err)
	}

	res, err := f.svc.TestChannel(ctx, f.hh.A, c.ID)
	if err != nil || !res.Sent {
		t.Fatalf("test send: %+v %v", res, err)
	}
	f.sender.mu.Lock()
	got := f.sender.sent
	f.sender.mu.Unlock()
	if len(got) != 1 || got[0].target.Token != "tk_secret" || got[0].msg.Link != "https://lh.test/settings" ||
		got[0].msg.Title != "Lifeholder: проверка" {
		t.Fatalf("sent %+v", got)
	}
	// The spouse cannot test, edit or delete it.
	if _, err := f.svc.TestChannel(ctx, f.hh.B, c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse test: %v", err)
	}
	if err := f.svc.DeleteChannel(ctx, f.hh.B, c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse delete: %v", err)
	}
	st, err := f.svc.Settings(ctx, f.hh.A)
	if err != nil || len(st.Channels) != 1 || st.Channels[0].LastSentAt == nil || len(st.Deliveries) != 1 ||
		st.Deliveries[0].Status != StatusSent || st.Prefs != DefaultPrefs {
		t.Errorf("settings %+v %v", st, err)
	}
	f.sender.err = &SendError{Code: "http_401"}
	if res, err := f.svc.TestChannel(ctx, f.hh.A, c.ID); err != nil || res.Sent || res.Code != "http_401" {
		t.Errorf("failed test: %+v %v", res, err)
	}

	// Webhooks only to allowed hosts.
	_, err = f.svc.CreateChannel(ctx, f.hh.A, NewChannel{Kind: KindWebhook, Label: "hook", Target: Target{URL: "https://evil.test/x"}})
	if !errors.Is(err, ErrHostNotAllowed) {
		t.Errorf("webhook host: %v", err)
	}
}

func TestDueReminderPushesExactlyOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	task := uuid.New()
	f.dl.by[f.hh.A.UserID] = []Deadline{
		{Key: "task:" + task.String(), Category: "other", Kind: "task", Label: "Kfz-Versicherung kündigen", Due: day0(3), TaskID: task},
		{Key: "task:far", Category: "other", Kind: "task", Label: "later", Due: day0(10), TaskID: uuid.New()},
		{Key: "task:snoozed", Category: "other", Kind: "task", Label: "snoozed", Due: day0(1), Snoozed: true, TaskID: uuid.New()},
	}
	for range 3 {
		if _, err := f.svc.PlanDue(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	f.sendAll(t)
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Kfz-Versicherung kündigen — через 3 дн." || msgs[0].Link != "https://lh.test/deadlines" ||
		msgs[0].Body != "Срок: 26.11.2026" {
		t.Fatalf("messages %+v", msgs)
	}
	// Later the same deadline is due today: one more («today»), still once.
	f.clock.Set(t0.AddDate(0, 0, 3))
	f.dl.by[f.hh.A.UserID][0].Due = day0(3)
	for range 2 {
		if _, err := f.svc.PlanDue(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 1 || !strings.HasPrefix(msgs[0].Title, "Сегодня: ") {
		t.Fatalf("today: %+v", msgs)
	}
	// The spouse, with no deadlines of their own visible, gets nothing.
	f.channel(t, f.hh.B, nil)
	if n, err := f.svc.PlanDue(ctx, f.hh.B); err != nil || n != 0 {
		t.Errorf("spouse planned %d: %v", n, err)
	}
}

func TestDueReminderSkippedWhenDoneOrMoved(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	f.dl.by[f.hh.A.UserID] = []Deadline{{Key: "task:1", Category: "other", Kind: "task", Label: "x", Due: day0(2)}}
	if n, err := f.svc.PlanDue(ctx, f.hh.A); err != nil || n != 1 {
		t.Fatalf("planned %d %v", n, err)
	}
	f.dl.by[f.hh.A.UserID] = nil // done meanwhile
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 0 {
		t.Fatalf("sent %+v", msgs)
	}
	if ds := f.deliveries(t, f.hh.A); len(ds) != 1 || ds[0].Status != StatusSkipped || ds[0].StatusCode != "gone" {
		t.Errorf("deliveries %+v", ds)
	}
}

func TestQuietHoursDeferTheSend(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.clock.Set(time.Date(2026, 11, 23, 23, 15, 0, 0, berlin))
	f.channel(t, f.hh.A, &Quiet{Start: 22 * 60, End: 7 * 60})
	task := uuid.New()
	f.subs[task] = Subject{Label: "Einspruch einlegen", Due: day0(20), Open: true}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: task, Visibility: scope.Private})
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
		t.Fatalf("route %d %v", n, err)
	}
	jobs := f.jobs.jobs
	want := time.Date(2026, 11, 24, 7, 0, 0, 0, berlin)
	if len(jobs) != 1 || jobs[0].opts == nil || !jobs[0].opts.ScheduledAt.Equal(want) {
		t.Fatalf("send job %+v", jobs)
	}
	if ds := f.deliveries(t, f.hh.A); len(ds) != 1 || !ds[0].SendAfter.Equal(want) || ds[0].Reason != ReasonEvent {
		t.Errorf("delivery %+v", ds)
	}
	f.clock.Set(want) // the scheduled job runs when the quiet hours end
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 1 || msgs[0].Title != "Новая задача: Einspruch einlegen" || msgs[0].Body != "Срок: 13.12.2026" {
		t.Errorf("messages %+v", msgs)
	}
}

func TestRouteRespectsVisibilityAndDedupes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	f.channel(t, f.hh.B, nil)
	h := &EventHandler{db: f.db, ins: f.jobs}

	// A's private to-do: only A is routed, and B's route (were it queued) finds nothing under RLS.
	private := uuid.New()
	f.subs[private] = Subject{Label: "Arzttermin privat", Due: day0(20), Open: true}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: private,
		Visibility: scope.Private, Origin: "action:rule"})
	e := f.loadEvent(t, f.hh.A, ev)
	if err := h.HandleEvent(ctx, e); err != nil {
		t.Fatal(err)
	}
	routes := take[RouteArgs](f.jobs)
	if len(routes) != 1 || routes[0].UserID != f.hh.A.UserID {
		t.Fatalf("routes %+v", routes)
	}
	if n, err := f.svc.Route(ctx, f.hh.B, ev); err != nil || n != 0 {
		t.Errorf("spouse route %d %v", n, err)
	}
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
		t.Errorf("owner route %d %v", n, err)
	}

	// A shared tax deadline reaches both; the task the rule makes from it dedupes into the same push.
	year := uuid.New()
	f.subs[year] = Subject{Year: 2025, Open: true}
	tev := f.publish(t, f.hh.A, events.Event{Kind: "tax.deadline_upcoming", SubjectKind: "tax_year", SubjectID: year,
		Visibility: scope.Household, Payload: json.RawMessage(`{"deadline_kind":"filing","year":2025,"due":"2026-07-31"}`)})
	if err := h.HandleEvent(ctx, f.loadEvent(t, f.hh.A, tev)); err != nil {
		t.Fatal(err)
	}
	routes = take[RouteArgs](f.jobs)
	if len(routes) != 2 {
		t.Fatalf("shared routes %+v", routes)
	}
	for _, r := range routes {
		if _, err := f.svc.Route(ctx, r.Scope(), r.EventID); err != nil {
			t.Fatal(err)
		}
	}
	taxTask := uuid.New()
	due := time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC)
	f.subs[taxTask] = Subject{Label: "File the tax return", Due: &due, Open: true, SourceKind: "tax_year", SourceID: year}
	ttev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: taxTask,
		Visibility: scope.Private, Origin: "action:rule"})
	if n, err := f.svc.Route(ctx, f.hh.A, ttev); err != nil || n != 0 {
		t.Errorf("task of the same deadline planned %d more: %v", n, err)
	}
	// An event not on the allowlist is ignored by the handler.
	other := f.publish(t, f.hh.A, events.Event{Kind: "task.updated", SubjectKind: "task", SubjectID: private, Visibility: scope.Household})
	if err := h.HandleEvent(ctx, f.loadEvent(t, f.hh.A, other)); err != nil || len(take[RouteArgs](f.jobs)) != 0 {
		t.Errorf("non-allowlisted event routed: %v", err)
	}

	f.sendAll(t)
	f.sender.mu.Lock()
	defer f.sender.mu.Unlock()
	perTopic := map[string][]string{}
	for _, s := range f.sender.sent {
		perTopic[s.target.Topic] = append(perTopic[s.target.Topic], s.msg.Title)
	}
	topicA, topicB := "secret-topic-"+f.hh.A.UserID.String()[:8], "secret-topic-"+f.hh.B.UserID.String()[:8]
	if got := strings.Join(perTopic[topicA], "|"); got != "Новая задача: Arzttermin privat|Сдать налоговую декларацию (Abgabefrist) 2025" {
		t.Errorf("A got %q", got)
	}
	if got := strings.Join(perTopic[topicB], "|"); got != "Сдать налоговую декларацию (Abgabefrist) 2025" {
		t.Errorf("B got %q", got)
	}
}

func TestOwnManualTaskAndMinimalDetail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := f.channel(t, f.hh.B, nil)
	if _, err := f.svc.UpdateChannel(ctx, f.hh.B, c.ID, ChannelPatch{Label: "phone", Enabled: true, Detail: DetailMinimal}); err != nil {
		t.Fatal(err)
	}
	f.channel(t, f.hh.A, nil)
	task := uuid.New()
	f.subs[task] = Subject{Label: "Shared chore", Open: true}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: task,
		Visibility: scope.Household, Origin: "user"})
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 0 {
		t.Errorf("own manual task pushed to its author: %d %v", n, err)
	}
	if n, err := f.svc.Route(ctx, f.hh.B, ev); err != nil || n != 1 {
		t.Fatalf("spouse route %d %v", n, err)
	}
	f.sendAll(t)
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Lifeholder" || strings.Contains(msgs[0].Body, "chore") {
		t.Errorf("minimal: %+v", msgs)
	}
	// Events switched off: nothing.
	if _, err := f.svc.SavePrefs(ctx, f.hh.B, Prefs{Events: false, Due: true, LeadDays: 3, Digest: true}); err != nil {
		t.Fatal(err)
	}
	ev2 := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: task,
		Visibility: scope.Household, Origin: "action:x"})
	if n, err := f.svc.Route(ctx, f.hh.B, ev2); err != nil || n != 0 {
		t.Errorf("events off: %d %v", n, err)
	}
	if _, err := f.svc.SavePrefs(ctx, f.hh.B, Prefs{LeadDays: 0}); !errors.Is(err, ErrInvalid) {
		t.Errorf("lead 0: %v", err)
	}
}

func TestDigestOncePerWeek(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	f.dl.by[f.hh.A.UserID] = []Deadline{
		{Key: "a", Category: "other", Kind: "task", Label: "Overdue thing", Due: day0(-3)},
		{Key: "b", Category: "tax", Kind: "filing", Year: 2025, Due: day0(4)},
		{Key: "c", Category: "other", Kind: "task", Label: "next week", Due: day0(9)},
	}
	for range 2 {
		if _, err := f.svc.PlanDigest(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	f.sendAll(t)
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].Title != "Неделя: сроков 1, просрочено 1" ||
		msgs[0].Body != "! 20.11 Overdue thing\n• 27.11 Сдать налоговую декларацию (Abgabefrist) 2025" {
		t.Fatalf("digest %+v", msgs)
	}
	if _, err := f.svc.SavePrefs(ctx, f.hh.A, Prefs{Events: true, Due: true, LeadDays: 3, Digest: false}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0.AddDate(0, 0, 7))
	if n, err := f.svc.PlanDigest(ctx, f.hh.A); err != nil || n != 0 {
		t.Errorf("digest off planned %d %v", n, err)
	}
}

func TestPeriodicFanOutListsMembersWithChannels(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	f.channel(t, f.hh.A, nil)
	w := &PeriodicWorker{db: f.db, ins: f.jobs, svc: f.svc}
	if err := w.Work(ctx, &river.Job[PeriodicArgs]{Args: PeriodicArgs{Digest: true}}); err != nil {
		t.Fatal(err)
	}
	got := take[DigestArgs](f.jobs)
	if len(got) != 1 || got[0].UserID != f.hh.A.UserID {
		t.Errorf("fan-out %+v", got)
	}
}

func TestCalendarFeeds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mineTask, sharedTask := uuid.New(), uuid.New()
	f.dl.by[f.hh.A.UserID] = []Deadline{
		{Key: "task:" + mineTask.String(), Category: "other", Kind: "task", Label: "Private Arzt", Due: day0(5),
			TaskID: mineTask, OwnerID: f.hh.A.UserID, Visibility: scope.Private},
		{Key: "task:" + sharedTask.String(), Category: "other", Kind: "task", Label: "Müll, Hausordnung", Due: day0(6),
			TaskID: sharedTask, OwnerID: f.hh.A.UserID, Visibility: scope.Household},
		{Key: "tax:filing:2025", Category: "tax", Kind: "filing", Year: 2025, Due: day0(200), Visibility: scope.Household},
		{Key: "undated", Category: "other", Kind: "task", Label: "No date", Visibility: scope.Household},
	}
	mine, err := f.svc.CreateFeed(ctx, f.hh.A, FeedMine)
	if err != nil {
		t.Fatal(err)
	}
	hh, err := f.svc.CreateFeed(ctx, f.hh.A, FeedHousehold)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(mine.URL, "https://lh.test/ics/") || !strings.HasSuffix(mine.URL, ".ics") || mine.Feed.TokenHint != tail(mine.Token, 4) {
		t.Errorf("feed %+v", mine)
	}
	// Only the hash is stored.
	var stored []byte
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_hash FROM notify_ics_tokens WHERE id = $1`, mine.Feed.ID).Scan(&stored)
	})
	if err != nil || strings.Contains(string(stored), mine.Token) || string(stored) != string(hashToken(mine.Token)) {
		t.Errorf("stored %x: %v", stored, err)
	}

	body, err := f.svc.Calendar(ctx, mine.Token)
	if err != nil {
		t.Fatal(err)
	}
	out := strings.ReplaceAll(string(body), "\r\n ", "")
	if !strings.Contains(out, "SUMMARY:Private Arzt") || !strings.Contains(out, `SUMMARY:Müll\, Hausordnung`) ||
		!strings.Contains(out, "SUMMARY:Сдать налоговую декларацию (Abgabefrist) 2025") || strings.Contains(out, "No date") ||
		!strings.Contains(out, "URL:https://lh.test/papers/tax/2025/summary") {
		t.Errorf("mine feed:\n%s", out)
	}
	body, err = f.svc.Calendar(ctx, hh.Token)
	if err != nil {
		t.Fatal(err)
	}
	out = string(body)
	if strings.Contains(out, "Private Arzt") || !strings.Contains(out, "Hausordnung") || !strings.Contains(out, "X-WR-CALNAME:Lifeholder — общие сроки") {
		t.Errorf("household feed:\n%s", out)
	}

	// The spouse cannot revoke it; the owner can, and the feed is gone (404).
	if err := f.svc.RevokeFeed(ctx, f.hh.B, mine.Feed.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse revoke: %v", err)
	}
	if err := f.svc.RevokeFeed(ctx, f.hh.A, mine.Feed.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Calendar(ctx, mine.Token); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoked: %v", err)
	}
	if _, err := f.svc.Calendar(ctx, strings.Repeat("A", 43)); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
	st, err := f.svc.Settings(ctx, f.hh.A)
	if err != nil || len(st.Feeds) != 1 || st.Feeds[0].ID != hh.Feed.ID || st.Feeds[0].LastUsedAt == nil {
		t.Errorf("feeds %+v %v", st.Feeds, err)
	}
}

func (f *fixture) loadEvent(t *testing.T, s scope.Scope, id uuid.UUID) events.Event {
	t.Helper()
	var e events.Event
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		e, err = events.Load(context.Background(), tx, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Quiet hours hold at send time too: a send that runs inside them (a retry, a late job) is
// deferred to their end instead of pushing.
func TestQuietHoursRecheckedAtSend(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.clock.Set(time.Date(2026, 11, 23, 21, 55, 0, 0, berlin))
	f.channel(t, f.hh.A, &Quiet{Start: 22 * 60, End: 7 * 60})
	task := uuid.New()
	f.subs[task] = Subject{Label: "Einspruch einlegen", Due: day0(20), Open: true}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: task, Visibility: scope.Private})
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
		t.Fatalf("route %d %v", n, err)
	}
	sends := take[SendArgs](f.jobs)
	if len(sends) != 1 {
		t.Fatalf("sends %+v", sends)
	}
	// The first attempt failed; the retry runs at 22:10.
	f.clock.Set(time.Date(2026, 11, 23, 22, 10, 0, 0, berlin))
	want := time.Date(2026, 11, 24, 7, 0, 0, 0, berlin)
	err := f.svc.Send(ctx, f.hh.A, sends[0].DeliveryID, false)
	if q, ok := errors.AsType[*QuietError](err); !ok || !q.Until.Equal(want) {
		t.Fatalf("send in quiet hours: %v", err)
	}
	if msgs := f.messages(); len(msgs) != 0 {
		t.Fatalf("pushed in quiet hours: %+v", msgs)
	}
	if ds := f.deliveries(t, f.hh.A); len(ds) != 1 || ds[0].Status != StatusPending || !ds[0].SendAfter.Equal(want) {
		t.Fatalf("delivery %+v", ds)
	}
	// The worker snoozes the job until then.
	w := &SendWorker{svc: f.svc}
	var snooze *river.JobSnoozeError
	if err := w.Work(scope.With(ctx, f.hh.A), &river.Job[SendArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 5},
		Args: sends[0]}); !errors.As(err, &snooze) || snooze.Duration != want.Sub(f.clock.Now()) {
		t.Fatalf("worker: %v", err)
	}
	f.clock.Set(want)
	if err := f.svc.Send(ctx, f.hh.A, sends[0].DeliveryID, false); err != nil {
		t.Fatal(err)
	}
	if msgs := f.messages(); len(msgs) != 1 {
		t.Errorf("after quiet hours: %+v", msgs)
	}
}

// The digest goes out on Monday at 07:00 (as the card says), not at the 08:00 of due reminders;
// the run on start fans out only on Monday morning.
func TestDigestMondaySeven(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	w := &PeriodicWorker{db: f.db, ins: f.jobs, svc: f.svc}
	for _, at := range []time.Time{
		time.Date(2026, 11, 23, 6, 30, 0, 0, berlin), // Monday before 07:00
		time.Date(2026, 11, 24, 7, 0, 0, 0, berlin),  // Tuesday
		time.Date(2026, 11, 29, 12, 0, 0, 0, berlin), // Sunday
	} {
		f.clock.Set(at)
		if err := w.Work(ctx, &river.Job[PeriodicArgs]{Args: PeriodicArgs{Digest: true}}); err != nil {
			t.Fatal(err)
		}
		if got := take[DigestArgs](f.jobs); len(got) != 0 {
			t.Errorf("%s: digest fanned out %+v", at, got)
		}
	}
	f.clock.Set(time.Date(2026, 11, 23, 6, 59, 30, 0, berlin)) // the scheduled run, a little early
	if err := w.Work(ctx, &river.Job[PeriodicArgs]{Args: PeriodicArgs{Digest: true}}); err != nil {
		t.Fatal(err)
	}
	if got := take[DigestArgs](f.jobs); len(got) != 1 {
		t.Fatalf("scheduled digest fan-out %+v", got)
	}
	if _, err := f.svc.PlanDigest(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 23, 7, 0, 0, 0, berlin)
	jobs := f.jobs.jobs
	if len(jobs) != 1 || jobs[0].opts == nil || !jobs[0].opts.ScheduledAt.Equal(want) {
		t.Fatalf("digest send job %+v", jobs)
	}
	if ds := f.deliveries(t, f.hh.A); len(ds) != 1 || ds[0].Reason != ReasonDigest || !ds[0].SendAfter.Equal(want) {
		t.Errorf("digest delivery %+v", ds)
	}
}

// A shared chore assigned to one member (recurring tasks' rotation, §9.23) reminds only that
// member: the due scan, the digest, the «mine» feed and the task.created push skip the other one,
// the household feed still lists it, and a push planned before a reassignment is skipped at send.
func TestAssignedChoreRemindsOnlyTheAssignee(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.channel(t, f.hh.A, nil)
	f.channel(t, f.hh.B, nil)
	chore := uuid.New()
	shared := func() []Deadline {
		return []Deadline{{Key: "task:" + chore.String(), Category: "other", Kind: "task", Label: "Bad putzen",
			Due: day0(1), TaskID: chore, OwnerID: f.hh.A.UserID, Visibility: scope.Household, AssigneeID: f.hh.A.UserID}}
	}
	f.dl.by[f.hh.A.UserID], f.dl.by[f.hh.B.UserID] = shared(), shared()

	if n, err := f.svc.PlanDue(ctx, f.hh.B); err != nil || n != 0 {
		t.Errorf("other member planned %d: %v", n, err)
	}
	if n, err := f.svc.PlanDue(ctx, f.hh.A); err != nil || n != 1 {
		t.Fatalf("assignee planned %d: %v", n, err)
	}
	// Reassigned to B before the send: A's planned reminder is skipped.
	for _, u := range []uuid.UUID{f.hh.A.UserID, f.hh.B.UserID} {
		f.dl.by[u][0].AssigneeID = f.hh.B.UserID
	}
	f.sendAll(t)
	if msgs := f.messages(); len(msgs) != 0 {
		t.Fatalf("sent after reassignment: %+v", msgs)
	}
	if ds := f.deliveries(t, f.hh.A); len(ds) != 1 || ds[0].StatusCode != "reassigned" {
		t.Errorf("A deliveries %+v", ds)
	}

	// Digest: B (now the assignee) sees it, A does not.
	for _, s := range []scope.Scope{f.hh.A, f.hh.B} {
		if _, err := f.svc.PlanDigest(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	f.sendAll(t)
	f.sender.mu.Lock()
	for _, s := range f.sender.sent {
		has := strings.Contains(s.msg.Body, "Bad putzen")
		if want := s.target.Topic == "secret-topic-"+f.hh.B.UserID.String()[:8]; has != want {
			t.Errorf("digest to %s has chore=%v", s.target.Topic, has)
		}
	}
	f.sender.sent = nil
	f.sender.mu.Unlock()

	// Feeds: A's «mine» feed leaves it out, the household feed keeps it.
	mine, err := f.svc.CreateFeed(ctx, f.hh.A, FeedMine)
	if err != nil {
		t.Fatal(err)
	}
	hh, err := f.svc.CreateFeed(ctx, f.hh.A, FeedHousehold)
	if err != nil {
		t.Fatal(err)
	}
	if body, err := f.svc.Calendar(ctx, mine.Token); err != nil || strings.Contains(string(body), "Bad putzen") {
		t.Errorf("mine feed lists B's chore: %v\n%s", err, body)
	}
	if body, err := f.svc.Calendar(ctx, hh.Token); err != nil || !strings.Contains(string(body), "Bad putzen") {
		t.Errorf("household feed lost the chore: %v\n%s", err, body)
	}

	// The next occurrence (made when A completed B's turn) pushes only to B.
	next := uuid.New()
	f.subs[next] = Subject{Label: "Bad putzen", Due: day0(14), Open: true, AssigneeID: f.hh.B.UserID}
	ev := f.publish(t, f.hh.A, events.Event{Kind: "task.created", SubjectKind: "task", SubjectID: next,
		Visibility: scope.Household, Origin: "system"})
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 0 {
		t.Errorf("non-assignee routed %d: %v", n, err)
	}
	if n, err := f.svc.Route(ctx, f.hh.B, ev); err != nil || n != 1 {
		t.Errorf("assignee routed %d: %v", n, err)
	}
	// Unassigned again: both are reminded (uuid.Nil = anyone).
	f.subs[next] = Subject{Label: "Bad putzen", Due: day0(14), Open: true}
	if n, err := f.svc.Route(ctx, f.hh.A, ev); err != nil || n != 1 {
		t.Errorf("unassigned routed %d: %v", n, err)
	}
}
