package shipments

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// recordingInserter stands in for River: it records what would have been enqueued.
type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) trackJobs() []TrackArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []TrackArgs
	for _, a := range r.args {
		if t, ok := a.(TrackArgs); ok {
			out = append(out, t)
		}
	}
	return out
}

func (r *recordingInserter) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = nil
}

// fakeCarrier answers Track with a scripted result and counts calls.
type fakeCarrier struct {
	id     CarrierID
	mu     sync.Mutex
	status Status
	events []Event
	err    error
	calls  int
}

func (f *fakeCarrier) ID() CarrierID        { return f.id }
func (f *fakeCarrier) Detect(n string) bool { return detects(f.id, n) }
func (f *fakeCarrier) set(st Status, evs []Event, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.events, f.err = st, evs, err
}
func (f *fakeCarrier) Track(context.Context, string) (Status, []Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.status, f.events, f.err
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	dhl    *fakeCarrier
	clock  *clock.Fake
	outbox *events.Outbox
	svc    *Service
}

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, dhl: &fakeCarrier{id: DHL}, clock: clock.NewFake(t0)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(catalog, f.jobs, f.clock)
	carriers := NewCarriers(nil)
	carriers[DHL] = f.dhl
	f.svc = NewService(d, f.outbox, f.jobs, carriers, f.clock, ServiceConfig{}, discard)
	return f
}

func (f *fixture) add(t *testing.T, s scope.Scope, in AddInput) Shipment {
	t.Helper()
	sh, created, err := f.svc.Add(context.Background(), s, in)
	if err != nil || !created {
		t.Fatalf("add: created=%v err=%v", created, err)
	}
	return sh
}

type eventRow struct {
	kind       string
	visibility scope.Visibility
}

// eventsFor lists the domain events about subject visible in s, oldest first.
func (f *fixture) eventsFor(t *testing.T, s scope.Scope, subject uuid.UUID) []eventRow {
	t.Helper()
	var out []eventRow
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind, visibility FROM events WHERE subject_id = $1 ORDER BY id`, subject)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e eventRow
			var v string
			if err := rows.Scan(&e.kind, &v); err != nil {
				return err
			}
			e.visibility = scope.Visibility(v)
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func kinds(rows []eventRow) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.kind
	}
	return out
}
