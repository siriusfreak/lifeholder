package budget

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
	if m.EventHandler().Name() != "budget" || m.Name() != "budget" {
		t.Error("names")
	}
	// Without ports the planner and overview still answer (nothing spent, nothing planned) —
	// exercised against the database in service_test.go.
	d := dailyAt{loc: time.UTC, hour: 7, mins: 45}
	if got := d.Next(time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 2, 7, 45, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
}
