package networth

import (
	"context"
	"errors"
	"testing"
	"time"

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

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	fin := &fakeFinance{}
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard,
		Sources: Sources{Finance: fin, Bookings: fin}})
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
	if m.EventHandler().Name() != "networth" {
		t.Error("handler name")
	}
	loc, _ := time.LoadLocation("Europe/Berlin")
	next := dailyAt{loc: loc, hour: 8, mins: 10}.Next(time.Date(2026, 11, 21, 9, 0, 0, 0, loc))
	if !next.Equal(time.Date(2026, 11, 22, 8, 10, 0, 0, loc)) {
		t.Errorf("next run %v", next)
	}
}
