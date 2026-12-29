package pension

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
	if m.EventHandler().Name() != "pension" {
		t.Error("handler name")
	}
}

func TestEventHandler(t *testing.T) {
	db := &nopDB{}
	ins := &recordingInserter{}
	h := &EventHandler{db: db, ins: ins, now: time.Now}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, kind := range []string{"payroll.payslip_imported", "document.extracted", "document.deleted", "finance.transaction_imported"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID}); err != nil {
			t.Fatal(err)
		}
	}
	got := ins.checks()
	if len(got) != 3 || got[0].UserID != owner.UserID {
		t.Errorf("checks %+v", got)
	}
}

func TestDailyAt(t *testing.T) {
	d := dailyAt{loc: time.UTC, hour: 8, mins: 10}
	if got := d.Next(time.Date(2026, 1, 1, 8, 20, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 2, 8, 10, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
}
