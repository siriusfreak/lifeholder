package events_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func insertOnlyClient(t *testing.T) *river.Client[pgx.Tx] {
	t.Helper()
	c, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func publish(t *testing.T, d *dbtest.DB, pub events.Publisher, s scope.Scope, e events.Event) events.Event {
	t.Helper()
	if e.ID == uuid.Nil {
		e.ID = uuid.Must(uuid.NewV7())
	}
	e.OwnerID, e.HouseholdID = s.UserID, s.HouseholdID
	ctx := context.Background()
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error { return pub.Publish(ctx, tx, e) }); err != nil {
		t.Fatalf("publish: %v", err)
	}
	return e
}

func docEvent(v scope.Visibility) events.Event {
	return events.Event{Kind: "document.created", SubjectKind: "document", SubjectID: uuid.New(), Visibility: v, Origin: "user"}
}

func TestPublishHubAndReplay(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	stranger := d.SeedHousehold(t).A
	pub := events.NewOutbox(nil, insertOnlyClient(t), clock.System{})

	hub := events.NewHub(func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, d.AppDSN) }, discard)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { _ = hub.Run(ctx) })
	defer func() { cancel(); wg.Wait() }()

	chA, unA := hub.Subscribe(h.A)
	chB, unB := hub.Subscribe(h.B)
	chS, unS := hub.Subscribe(stranger)
	defer unA()
	defer unB()
	defer unS()
	time.Sleep(300 * time.Millisecond) // let LISTEN start

	priv := publish(t, d, pub, h.A, docEvent(scope.Private))
	shared := publish(t, d, pub, h.A, docEvent(scope.Household))

	recv := func(ch <-chan events.Notice) []uuid.UUID {
		var ids []uuid.UUID
		timeout := time.After(2 * time.Second)
		for {
			select {
			case n := <-ch:
				ids = append(ids, n.ID)
			case <-timeout:
				return ids
			}
			if len(ids) == 2 {
				return ids
			}
		}
	}
	if got := recv(chA); len(got) != 2 || got[0] != priv.ID || got[1] != shared.ID {
		t.Errorf("A got %v", got)
	}
	if got := recv(chB); len(got) != 1 || got[0] != shared.ID {
		t.Errorf("B got %v, want only the household event", got)
	}
	select {
	case n := <-chS:
		t.Errorf("stranger got %+v", n)
	default:
	}

	// Rows and dispatch jobs exist; the jobs carry ids only.
	var events_, jobsN int
	if err := d.AsSystem(context.Background(), "test", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&events_); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'events.dispatch' AND args ? 'event_id' AND args ? 'user_id'`).Scan(&jobsN)
	}); err != nil {
		t.Fatal(err)
	}
	if events_ != 2 || jobsN != 2 {
		t.Errorf("events=%d dispatch jobs=%d", events_, jobsN)
	}

	// Replay: B after nothing sees only the shared event; limit overflow asks for a reset.
	replay := func(s scope.Scope, after uuid.UUID, limit int) ([]events.Notice, bool) {
		var ns []events.Notice
		var ok bool
		if err := d.InScope(context.Background(), s, func(tx pgx.Tx) error {
			var err error
			ns, ok, err = events.Replay(context.Background(), tx, after, limit)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ns, ok
	}
	if ns, ok := replay(h.B, uuid.Nil, 10); !ok || len(ns) != 1 || ns[0].ID != shared.ID {
		t.Errorf("B replay = %v %v", ns, ok)
	}
	if ns, ok := replay(h.A, priv.ID, 10); !ok || len(ns) != 1 || ns[0].ID != shared.ID {
		t.Errorf("A replay after priv = %v %v", ns, ok)
	}
	if _, ok := replay(h.A, uuid.Nil, 1); ok {
		t.Error("replay over limit should ask for reset")
	}
}

func TestPublishRejects(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	cat, _ := events.NewCatalog(events.KindSpec{Kind: "document.created", SubjectKind: "document"})
	pub := events.NewOutbox(cat, insertOnlyClient(t), clock.System{})
	ctx := context.Background()
	tests := []struct {
		name   string
		as     scope.Scope
		mutate func(*events.Event)
	}{
		{"undeclared kind", h.A, func(e *events.Event) { e.Kind = "document.exploded" }},
		{"private event for spouse", h.A, func(e *events.Event) { e.OwnerID = h.B.UserID }},
		{"other household", h.A, func(e *events.Event) { e.HouseholdID = uuid.New(); e.Visibility = scope.Household }},
		// The dispatcher runs an event in its owner's scope: B must not start A's rules.
		{"household event owned by spouse", h.A, func(e *events.Event) { e.OwnerID = h.B.UserID; e.Visibility = scope.Household }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := docEvent(scope.Private)
			e.OwnerID, e.HouseholdID = tc.as.UserID, tc.as.HouseholdID
			tc.mutate(&e)
			err := d.InScope(ctx, tc.as, func(tx pgx.Tx) error { return pub.Publish(ctx, tx, e) })
			if err == nil {
				t.Fatal("publish accepted")
			}
		})
	}
}

type recordingHandler struct {
	mu   sync.Mutex
	seen []events.Event
	err  error
}

func (r *recordingHandler) Name() string { return "recorder" }
func (r *recordingHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if _, ok := scope.From(ctx); !ok {
		return errors.New("handler called without scope")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = append(r.seen, e)
	return r.err
}

func TestDispatcher(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	pub := events.NewOutbox(nil, insertOnlyClient(t), clock.System{})
	metrics := observability.NewJobMetrics(observability.NewRegistry())

	root := publish(t, d, pub, h.A, docEvent(scope.Private))
	deep := docEvent(scope.Private)
	deep.Depth = events.MaxDepth
	deep.Origin = "action:run1"
	deep = publish(t, d, pub, h.A, deep)

	tests := []struct {
		name       string
		as         scope.Scope
		id         uuid.UUID
		handlerErr error
		wantSeen   int
		wantEvent  river.EventKind
		wantErr    bool
	}{
		{"handled", h.A, root.ID, nil, 1, river.EventKindJobCompleted, false},
		{"loop cut", h.A, deep.ID, nil, 0, river.EventKindJobCompleted, false},
		{"wrong scope cancels", h.B, root.ID, nil, 0, river.EventKindJobCancelled, false},
		{"handler error retries", h.A, root.ID, errors.New("boom"), 1, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recordingHandler{err: tc.handlerErr}
			w := events.NewDispatcher(d, discard, metrics, rec)
			res, err := jobstest.Run(t, d, w, events.DispatchArgs{ScopedArgs: jobs.Scoped(tc.as), EventID: tc.id}, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if !tc.wantErr && res.EventKind != tc.wantEvent {
				t.Fatalf("event = %s", res.EventKind)
			}
			if len(rec.seen) != tc.wantSeen {
				t.Fatalf("handler saw %d events", len(rec.seen))
			}
			if tc.wantSeen == 1 && (rec.seen[0].ID != root.ID || rec.seen[0].Visibility != scope.Private || rec.seen[0].Origin != "user") {
				t.Fatalf("loaded %+v", rec.seen[0])
			}
		})
	}
}
