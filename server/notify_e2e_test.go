package server

import (
	"context"
	"github.com/siriusfreak/lifeholder/plugins/ntfy"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/internal/tasks"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type notifyJobs struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (j *notifyJobs) InsertTx(_ context.Context, _ pgx.Tx, a river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.args = append(j.args, a)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (j *notifyJobs) InsertManyTx(ctx context.Context, tx pgx.Tx, ps []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	out := make([]*rivertype.JobInsertResult, len(ps))
	for i, p := range ps {
		out[i], _ = j.InsertTx(ctx, tx, p.Args, p.InsertOpts)
	}
	return out, nil
}

func (j *notifyJobs) drain() []river.JobArgs {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := j.args
	j.args = nil
	return out
}

type pushRecorder struct {
	mu  sync.Mutex
	got map[string][]string // ntfy topic -> titles
}

func (p *pushRecorder) Send(_ context.Context, _ notify.ChannelKind, t notify.Target, m notify.Message) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.got[t.Topic] = append(p.got[t.Topic], m.Title)
	return nil
}

// TestNotifyEndToEndPrivacy runs notify over the real tasks module and RLS: the owner's private
// to-do reaches only the owner (once), a shared one reaches both, the household feed lists only
// shared deadlines, and a revoked feed is 404.
func TestNotifyEndToEndPrivacy(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	loc, _ := time.LoadLocation("Europe/Berlin")
	clk := clock.NewFake(time.Date(2026, 11, 23, 10, 0, 0, 0, loc))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cat, err := events.NewCatalog(tasks.KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	taskSvc := tasks.NewService(d, events.NewOutbox(cat, &notifyJobs{}, clk), clk, logger)
	sealer, err := crypto.NewSealer(map[string][]byte{"k": []byte(strings.Repeat("s", 32))}, "k")
	if err != nil {
		t.Fatal(err)
	}
	jobs, push := &notifyJobs{}, &pushRecorder{got: map[string][]string{}}
	m, err := notify.New(notify.Deps{DB: d, Jobs: jobs, Sealer: sealer, Sender: push,
		Deadlines: notifyDeadlines{tasks: taskSvc}, PublicOrigin: "https://lh.test", Clock: clk, Location: loc, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.UseSubjects(notify.SubjectSource{Kind: tasks.SubjectKind, Reader: notifyTasks{tasks: taskSvc}}); err != nil {
		t.Fatal(err)
	}
	// The ntfy plugin's channel kind, as the app binds it (bindNotify) and declares its key.
	if err := m.UseChannels(&ntfy.Channel{}); err != nil {
		t.Fatal(err)
	}
	reg, err := vocab.New(nil, vocab.Declared{Unit: "notify", Sets: m.VocabularySets()},
		vocab.Declared{Unit: "ntfy", Entries: (&ntfy.Module{}).Vocabulary()})
	if err != nil {
		t.Fatal(err)
	}
	m.UseVocabulary(reg)
	svc := m.Service()
	for _, s := range []scope.Scope{hh.A, hh.B} {
		if _, err := svc.CreateChannel(ctx, s, notify.NewChannel{Kind: notify.KindNtfy, Label: "phone",
			Target: notify.Target{Topic: "t-" + s.UserID.String()}}); err != nil {
			t.Fatal(err)
		}
	}
	day := func(n int) *time.Time {
		x := time.Date(2026, 11, 23+n, 0, 0, 0, 0, time.UTC)
		return &x
	}
	private, _, err := taskSvc.Create(ctx, hh.A, tasks.NewTask{Title: "Private Arzt", Due: day(3), Visibility: scope.Private,
		Origin: tasks.OriginModule, SourceKind: "document", SourceID: uuid.New(), DedupeKey: "doc:x"})
	if err != nil {
		t.Fatal(err)
	}
	shared, _, err := taskSvc.Create(ctx, hh.A, tasks.NewTask{Title: "Müll rausbringen", Due: day(2), Visibility: scope.Household,
		Origin: tasks.OriginUser})
	if err != nil {
		t.Fatal(err)
	}

	// Dispatch both task.created events through the handler, then every queued job.
	handler := m.EventHandler()
	for _, id := range []uuid.UUID{private.ID, shared.ID} {
		var e events.Event
		err := d.InScope(ctx, hh.A, func(tx pgx.Tx) error {
			var evID uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT id FROM events WHERE subject_id = $1 AND kind = 'task.created'`, id).Scan(&evID); err != nil {
				return err
			}
			e, err = events.Load(ctx, tx, evID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := handler.HandleEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	// The spouse is also asked about the private event directly: RLS hides it.
	var privateEvent uuid.UUID
	if err := d.InScope(ctx, hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM events WHERE subject_id = $1`, private.ID).Scan(&privateEvent)
	}); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.Route(ctx, hh.B, privateEvent); err != nil || n != 0 {
		t.Errorf("spouse routed the private event: %d %v", n, err)
	}
	run := func() {
		for _, a := range jobs.drain() {
			var err error
			switch a := a.(type) {
			case notify.RouteArgs:
				_, err = svc.Route(ctx, a.Scope(), a.EventID)
			case notify.SendArgs:
				err = svc.Send(ctx, a.Scope(), a.DeliveryID, false)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	run()
	run()
	for range 2 {
		for _, s := range []scope.Scope{hh.A, hh.B} {
			if _, err := svc.PlanDue(ctx, s); err != nil {
				t.Fatal(err)
			}
		}
		run()
	}
	a, b := push.got["t-"+hh.A.UserID.String()], push.got["t-"+hh.B.UserID.String()]
	if strings.Join(a, "|") != "Private Arzt — через 3 дн.|Müll rausbringen — через 2 дн." &&
		strings.Join(a, "|") != "Müll rausbringen — через 2 дн.|Private Arzt — через 3 дн." {
		t.Errorf("owner got %q", a)
	}
	if strings.Join(b, "|") != "Müll rausbringen — через 2 дн." {
		t.Errorf("spouse got %q", b)
	}

	// Calendar feeds over HTTP, outside /api and without a session.
	mux := http.NewServeMux()
	m.PublicRoutes(mux)
	public := notify.RedactFeedPath(mux) // as newMux wraps it
	get := func(url string) (int, string) {
		path := strings.TrimPrefix(url, "https://lh.test")
		w := httptest.NewRecorder()
		public.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code, w.Body.String()
	}
	household, err := svc.CreateFeed(ctx, hh.A, notify.FeedHousehold)
	if err != nil {
		t.Fatal(err)
	}
	code, body := get(household.URL)
	if code != http.StatusOK || !strings.Contains(body, "Müll rausbringen") || strings.Contains(body, "Private Arzt") {
		t.Errorf("household feed %d:\n%s", code, body)
	}
	mineA, _ := svc.CreateFeed(ctx, hh.A, notify.FeedMine)
	if code, body := get(mineA.URL); code != http.StatusOK || !strings.Contains(body, "Private Arzt") {
		t.Errorf("owner's feed %d:\n%s", code, body)
	}
	mineB, _ := svc.CreateFeed(ctx, hh.B, notify.FeedMine)
	if code, body := get(mineB.URL); code != http.StatusOK || strings.Contains(body, "Private Arzt") || !strings.Contains(body, "Müll") {
		t.Errorf("spouse's feed %d:\n%s", code, body)
	}
	if err := svc.RevokeFeed(ctx, hh.A, household.Feed.ID); err != nil {
		t.Fatal(err)
	}
	if code, _ := get(household.URL); code != http.StatusNotFound {
		t.Errorf("revoked feed: %d", code)
	}
}
