package rent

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

type nopDB struct{}

func (nopDB) InScope(_ context.Context, _ scope.Scope, fn func(pgx.Tx) error) error { return fn(nil) }

func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func eventOf(kind, origin string, vis scope.Visibility, s scope.Scope) events.Event {
	return events.Event{ID: uuid.New(), Kind: kind, Origin: origin, Visibility: vis, OwnerID: s.UserID, HouseholdID: s.HouseholdID}
}

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard})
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
	if m.EventHandler().Name() != "rent" || m.Name() != "rent" {
		t.Error("names")
	}
}

func TestDailyAt(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Berlin")
	d := dailyAt{loc: loc, hour: 8, mins: 15}
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, loc)
	if got := d.Next(now); !got.Equal(time.Date(2026, 11, 22, 8, 15, 0, 0, loc)) {
		t.Errorf("next %s", got)
	}
}
