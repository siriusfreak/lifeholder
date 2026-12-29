package jobstest

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertest"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// Run inserts args and works the job once through the production middleware stack (scope,
// redaction, tracing) inside a transaction that is rolled back afterwards. The worker's own
// db.InScope transactions are separate and commit normally, so their effects are visible to the
// test. The returned error is a real failure; snooze/cancel show up in the result's EventKind.
func Run[T river.JobArgs](t testing.TB, d *dbtest.DB, w river.Worker[T], args T, opts *river.InsertOpts) (*rivertest.WorkResult, error) {
	t.Helper()
	ctx := context.Background()
	cfg := jobs.RiverConfig(jobs.ClientConfig{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}, nil)
	cfg.Queues = nil // rivertest works jobs directly; queues would require a worker bundle
	tw := rivertest.NewWorker(t, riverpgxv5.New(nil), cfg, w)

	tx, err := d.App().Begin(ctx)
	if err != nil {
		t.Fatalf("jobstest: begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	return tw.Work(ctx, t, tx, args, opts)
}

// Tx begins a transaction on the app pool for inserting jobs in tests (e.g. to assert what a
// publisher enqueued). The caller rolls it back or commits.
func Tx(t testing.TB, d *dbtest.DB) pgx.Tx {
	t.Helper()
	tx, err := d.App().Begin(context.Background())
	if err != nil {
		t.Fatalf("jobstest: begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	return tx
}
