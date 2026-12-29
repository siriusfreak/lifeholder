package jobctl_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type upkeepArgs struct {
	jobs.ScopedArgs
}

func (upkeepArgs) Kind() string { return "test.upkeep" }

// InsertOpts are the periodic run's: once per day per owner.
func (upkeepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 24 * time.Hour}}
}

func noop(context.Context, scope.Scope, jobctl.Args) (jobctl.Result, error) {
	return jobctl.Result{}, nil
}

func TestNewSetValidates(t *testing.T) {
	for _, bad := range [][]jobctl.Trigger{
		{{Name: "Upkeep", Run: noop}},
		{{Name: "finance", Run: noop}},
		{{Name: "finance.upkeep"}},
		{{Name: "finance.upkeep", Run: noop}, {Name: "finance.upkeep", Run: noop}},
		{{Name: "finance.upkeep", Run: noop, Needs: "month"}},
	} {
		if _, err := jobctl.NewSet(bad...); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestRunChecksAllowListMailAndArgs(t *testing.T) {
	calls := 0
	run := func(_ context.Context, _ scope.Scope, a jobctl.Args) (jobctl.Result, error) {
		calls++
		return jobctl.Result{Queued: true, Detail: a.Year}, nil
	}
	set, err := jobctl.NewSet(
		jobctl.Trigger{Name: "tax.evaluate", Needs: jobctl.NeedsYear, Run: run, Covers: []string{"tax.evaluate"}},
		jobctl.Trigger{Name: "mail.sync", Mail: true, Run: run},
		jobctl.Trigger{Name: "payroll.parse_document", Needs: jobctl.NeedsID, Run: run},
	)
	if err != nil {
		t.Fatal(err)
	}
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := context.Background()
	if _, err := set.Run(ctx, sc, "river.trigger_now", jobctl.Args{}, true); !errors.Is(err, jobctl.ErrUnknown) {
		t.Fatalf("unknown = %v", err)
	}
	if _, err := set.Run(ctx, sc, "finance.sync_account", jobctl.Args{}, true); !errors.Is(err, jobctl.ErrUnknown) {
		t.Fatalf("excluded kind = %v", err)
	}
	if _, err := set.Run(ctx, sc, "mail.sync", jobctl.Args{}, false); !errors.Is(err, jobctl.ErrMail) {
		t.Fatalf("mail without mail = %v", err)
	}
	if _, err := set.Run(ctx, sc, "tax.evaluate", jobctl.Args{}, true); !errors.Is(err, jobctl.ErrArgs) {
		t.Fatalf("missing year = %v", err)
	}
	if _, err := set.Run(ctx, sc, "payroll.parse_document", jobctl.Args{}, true); !errors.Is(err, jobctl.ErrArgs) {
		t.Fatalf("missing id = %v", err)
	}
	if _, err := set.Run(ctx, scope.Scope{}, "mail.sync", jobctl.Args{}, true); err == nil {
		t.Fatal("ran without a scope")
	}
	if calls != 0 {
		t.Fatalf("refused runs ran %d times", calls)
	}
	if res, err := set.Run(ctx, sc, "tax.evaluate", jobctl.Args{Year: 2026}, false); err != nil || res.Detail != 2026 {
		t.Fatalf("run = %+v, %v", res, err)
	}
	if set.Covering("tax.evaluate") != "tax.evaluate" || set.Covering("mail.sync_account") != "" {
		t.Fatal("covering")
	}
	tl, err := set.Tool()
	if err != nil {
		t.Fatal(err)
	}
	if _, isOp := agenttools.Op(tl); !isOp || tl.Name() != jobctl.ToolRunJob {
		t.Fatal("run_job is not an operator tool")
	}
}

func TestOnDemandUniqueness(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insert := func(s scope.Scope, opts *river.InsertOpts) jobctl.Result {
		t.Helper()
		var res jobctl.Result
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			r, err := client.InsertTx(ctx, tx, upkeepArgs{ScopedArgs: jobs.Scoped(s)}, opts)
			res = jobctl.FromInsert(r)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return res
	}
	// The daily run is queued (ByPeriod) and a manual run does not collapse with it.
	periodic := insert(h.A, nil)
	manual := insert(h.A, jobctl.OnDemand())
	if periodic.Deduplicated || manual.Deduplicated || manual.JobIDs[0] == periodic.JobIDs[0] {
		t.Fatalf("periodic %+v, manual %+v", periodic, manual)
	}
	// A second manual run while the first is unfinished is one job.
	again := insert(h.A, jobctl.OnDemand())
	if !again.Deduplicated || again.JobIDs[0] != manual.JobIDs[0] {
		t.Fatalf("second manual run = %+v", again)
	}
	// Per owner: B's run is B's own job.
	if b := insert(h.B, jobctl.OnDemand()); b.Deduplicated {
		t.Fatalf("B's run collapsed with A's: %+v", b)
	}
	var owners []string
	if err := d.Unscoped(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT args->>'user_id' FROM river_job WHERE kind = 'test.upkeep' ORDER BY id`)
		if err != nil {
			return err
		}
		owners, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(owners, ",") != strings.Join([]string{h.A.UserID.String(), h.A.UserID.String(), h.B.UserID.String()}, ",") {
		t.Fatalf("owners = %v", owners)
	}
}
