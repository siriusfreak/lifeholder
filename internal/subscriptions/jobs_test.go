package subscriptions

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestDetectJobsWithRiver inserts the detection jobs through a real River client: River validates
// the uniqueness options on insert (a custom state set must contain running), which the recording
// inserter of the other tests does not. A request that arrives while the member's run works queues
// exactly one follow-up run.
func TestDetectJobsWithRiver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := jobs.NewCollector()
	if err := jobs.AddWorker(c, &DetectWorker{svc: f.svc, logger: discard}); err != nil {
		t.Fatal(err)
	}
	if err := jobs.AddWorker(c, &PeriodicWorker{db: f.db}); err != nil {
		t.Fatal(err)
	}
	client, err := jobs.NewClient(f.db.App(), c, jobs.ClientConfig{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	A := f.hh.A
	h := &EventHandler{db: f.db, ins: client, now: f.clock.Now}
	imported := events.Event{Kind: financeTxImported, OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private}
	type row struct {
		user  string
		rerun bool
		state string
	}
	detectJobs := func() []row {
		t.Helper()
		var out []row
		err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT args->>'user_id', coalesce((args->>'rerun')::bool, false), state::text
				FROM river_job WHERE kind = 'subscriptions.detect' ORDER BY id`)
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
				var x row
				err := r.Scan(&x.user, &x.rerun, &x.state)
				return x, err
			})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for range 2 {
		if err := h.HandleEvent(ctx, imported); err != nil {
			t.Fatalf("event handler insert: %v", err)
		}
	}
	if got := detectJobs(); len(got) != 1 || got[0].rerun {
		t.Fatalf("queued runs %+v, want one collapsed run", got)
	}
	// The run starts working; new input arrives mid-run.
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() WHERE kind = 'subscriptions.detect'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := h.HandleEvent(ctx, imported); err != nil {
			t.Fatalf("event handler insert mid-run: %v", err)
		}
	}
	got := detectJobs()
	if len(got) != 2 || !got[1].rerun || got[1].user != A.UserID.String() {
		t.Fatalf("runs after mid-run input %+v, want the running one plus one follow-up", got)
	}
	// The daily fan-out and the shared-booking fan-out insert through the same options.
	if err := (&PeriodicWorker{db: f.db, ins: client}).Work(ctx, &river.Job[PeriodicArgs]{}); err != nil {
		t.Fatalf("periodic fan-out: %v", err)
	}
	shared := imported
	shared.Visibility = scope.Household
	if err := h.HandleEvent(ctx, shared); err != nil {
		t.Fatalf("household fan-out: %v", err)
	}
	users := map[string]int{}
	for _, r := range detectJobs() {
		users[r.user]++
	}
	if users[f.hh.B.UserID.String()] != 1 || users[A.UserID.String()] != 2 {
		t.Fatalf("runs per member %v", users)
	}
}
