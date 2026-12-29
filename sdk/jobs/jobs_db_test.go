package jobs_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type readArgs struct {
	jobs.ScopedArgs
	RowID uuid.UUID `json:"row_id"`
}

func (readArgs) Kind() string { return "test.read" }

// readWorker reads one evidence row in the job's scope and records whether it was visible.
type readWorker struct {
	river.WorkerDefaults[readArgs]
	db   jobs.ScopedDB
	seen *bool
}

func (w *readWorker) Work(ctx context.Context, job *river.Job[readArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE id = $1`, job.Args.RowID).Scan(&n)
		*w.seen = n == 1
		return err
	})
}

func TestWorkerRunsInJobScope(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	var row uuid.UUID
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id)
			VALUES ($1, $2, 'a', gen_random_uuid(), 'b', gen_random_uuid()) RETURNING id`, h.A.UserID, h.ID).Scan(&row)
	}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		as       scope.Scope
		wantSeen bool
	}{
		{"owner's job sees private row", h.A, true},
		{"spouse's job does not", h.B, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var seen bool
			res, err := jobstest.Run(t, d, &readWorker{db: d, seen: &seen}, readArgs{ScopedArgs: jobs.Scoped(tc.as), RowID: row}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res.EventKind != river.EventKindJobCompleted || seen != tc.wantSeen {
				t.Fatalf("event=%s seen=%v", res.EventKind, seen)
			}
		})
	}
}

type unscopedArgs struct{}

func (unscopedArgs) Kind() string { return "test.unscoped" }

type unscopedWorker struct {
	river.WorkerDefaults[unscopedArgs]
	db jobs.ScopedDB
}

func (w *unscopedWorker) Work(ctx context.Context, _ *river.Job[unscopedArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(pgx.Tx) error { return nil })
}

func TestUnscopedJobCannotUseInJobScope(t *testing.T) {
	d := dbtest.New(t)
	_, err := jobstest.Run(t, d, &unscopedWorker{db: d}, unscopedArgs{}, nil)
	if !errors.Is(err, scope.ErrMissing) || !strings.Contains(err.Error(), "job has no scope") {
		t.Fatalf("err = %v", err)
	}
}

type tickArgs struct {
	jobs.ScopedArgs
	UserRow uuid.UUID `json:"user_row"`
}

func (tickArgs) Kind() string { return "test.tick" }

type recordingInserter struct{ params []river.InsertManyParams }

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, p []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.params = p
	return make([]*rivertype.JobInsertResult, len(p)), nil
}

func TestFanOut(t *testing.T) {
	d := dbtest.New(t)
	h1 := d.SeedHousehold(t)
	h2 := d.SeedHousehold(t)
	ctx := context.Background()
	ins := &recordingInserter{}
	build := func(tg jobs.Target) (river.JobArgs, *river.InsertOpts) {
		return tickArgs{ScopedArgs: jobs.Scoped(tg.Scope), UserRow: tg.ID}, &river.InsertOpts{Queue: jobs.QueueDefault}
	}
	n, err := jobs.FanOut(ctx, d, ins, "test fan-out", `SELECT id, id, household_id FROM users ORDER BY id`, build)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 || len(ins.params) != 4 {
		t.Fatalf("n = %d", n)
	}
	want := map[uuid.UUID]scope.Scope{h1.A.UserID: h1.A, h1.B.UserID: h1.B, h2.A.UserID: h2.A, h2.B.UserID: h2.B}
	for _, p := range ins.params {
		a := p.Args.(tickArgs)
		if want[a.UserRow] != a.Scope() {
			t.Errorf("job for %s has scope %+v", a.UserRow, a.Scope())
		}
	}
	if _, err := jobs.FanOut(ctx, d, ins, "test", `SELECT id, email, household_id, role FROM users`, build); err == nil {
		t.Fatal("query with 4 columns accepted")
	}
	if _, err := jobs.FanOut(ctx, d, ins, "", `SELECT id, id, household_id FROM users`, build); err == nil {
		t.Fatal("empty reason accepted")
	}
}

func TestClientStartsAndStops(t *testing.T) {
	d := dbtest.New(t)
	c := jobs.NewCollector()
	if err := jobs.AddWorker(c, &unscopedWorker{db: d}); err != nil {
		t.Fatal(err)
	}
	client, err := jobs.NewClient(d.App(), c, jobs.ClientConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := jobs.Shutdown(ctx, client, 5e9, 5e9); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
