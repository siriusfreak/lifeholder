package permits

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
	if m.Name() != "permits" || m.EventHandler().Name() != "permits" {
		t.Error("names")
	}
}

func TestEventHandler(t *testing.T) {
	ins := &recordingInserter{}
	h := &EventHandler{db: nopDB{}, ins: ins, now: time.Now}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, kind := range []string{"payroll.payslip_imported", "calendar.synced", "document.extracted", "finance.transaction_imported"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID}); err != nil {
			t.Fatal(err)
		}
	}
	got := ins.checks()
	if len(got) != 3 || got[0].UserID != owner.UserID {
		t.Errorf("checks %+v", got)
	}
	// An event's run is debounced; a run asked for at once is unique apart from it (ByArgs), so a
	// person's change or «Проверить сейчас» never collapses into a run scheduled a minute out.
	for _, c := range got {
		if c.Now {
			t.Errorf("a debounced check is marked as asked for at once: %+v", c)
		}
	}
	if err := queueCheck(context.Background(), ins, nil, owner, nil); err != nil {
		t.Fatal(err)
	}
	if all := ins.checks(); !all[len(all)-1].Now {
		t.Errorf("an at-once check is not marked: %+v", all[len(all)-1])
	}
}

func TestDailyAt(t *testing.T) {
	d := dailyAt{loc: time.UTC, hour: 7, mins: 55}
	if got := d.Next(time.Date(2026, 1, 1, 8, 0, 0, 0, time.UTC)); !got.Equal(time.Date(2026, 1, 2, 7, 55, 0, 0, time.UTC)) {
		t.Errorf("next %s", got)
	}
}
