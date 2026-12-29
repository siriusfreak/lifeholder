package receivables

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type nopDB struct{ calls int }

func (d *nopDB) InScope(_ context.Context, _ scope.Scope, fn func(pgx.Tx) error) error {
	d.calls++
	return fn(nil)
}

func (*nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Deps{DB: &nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Fatal(err)
	}
	if m.EventHandler().Name() != "receivables" {
		t.Error("handler name")
	}
}

func TestEventHandler(t *testing.T) {
	db := &nopDB{}
	ins := &recordingInserter{}
	h := &EventHandler{db: db, ins: ins, now: time.Now}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, kind := range []string{"finance.transaction_imported", "calendar.synced", "subscription.updated", "document.created"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID}); err != nil {
			t.Fatal(err)
		}
	}
	if ins.checks() != 3 || db.calls != 3 {
		t.Errorf("queued %d runs in %d scopes", ins.checks(), db.calls)
	}
}

func TestDailyAt(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	d := dailyAt{loc: loc, hour: 8, mins: 5}
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, loc)
	if got := d.Next(now); !got.Equal(time.Date(2026, 11, 22, 8, 5, 0, 0, loc)) {
		t.Errorf("next %s", got)
	}
}
