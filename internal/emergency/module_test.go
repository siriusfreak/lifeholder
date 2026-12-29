package emergency

import (
	"context"
	"errors"
	"testing"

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
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Tasks: newFakeTasks(), Logger: discard})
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
	if m.Name() != "emergency" {
		t.Error("name")
	}
}

func TestProblemMapping(t *testing.T) {
	for err, want := range map[error]int{ErrNotFound: 404, ErrForbidden: 403, ErrSecret: 422, ErrInvalid: 400, scope.ErrMissing: 401} {
		p, ok := problem(err)
		if !ok || p.status != want {
			t.Errorf("%v: %d", err, p.status)
		}
	}
}
