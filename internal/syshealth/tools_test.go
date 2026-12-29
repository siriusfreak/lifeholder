package syshealth

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func (f *fixture) state(t *testing.T, id int64) string {
	t.Helper()
	var st string
	if err := f.db.Unscoped(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT state::text FROM river_job WHERE id = $1`, id).Scan(&st)
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestSystemStatusIsOwnAndMailGated(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	run := func(context.Context, scope.Scope, jobctl.Args) (jobctl.Result, error) { return jobctl.Result{}, nil }
	triggers, err := jobctl.NewSet(jobctl.Trigger{Name: "finance.match_receipts", Covers: []string{"finance.match_receipts"}, Run: run},
		jobctl.Trigger{Name: "tax.refresh_elster", Covers: []string{"tax.elster_refresh"}, Mail: true, Run: run})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.triggers = func() *jobctl.Set { return triggers }
	ctx := t.Context()
	a, b := f.hh.A, f.hh.B
	fin := now.Add(-5 * time.Minute)
	mailJob := f.job(t, &a, "mail.sync_account", "live_google", "discarded", &fin, now.Add(-10*time.Minute))
	matchJob := f.job(t, &a, "finance.match_receipts", "default", "discarded", &fin, now.Add(-9*time.Minute))
	spouseJob := f.job(t, &b, "finance.match_receipts", "default", "discarded", &fin, now.Add(-8*time.Minute))
	elsterJob := f.job(t, &a, "tax.elster_refresh", "default", "discarded", &fin, now.Add(-7*time.Minute))
	f.job(t, nil, "fx.sync", "default", "available", nil)

	ids := func(o StatusOut) []int64 {
		var out []int64
		for _, fl := range o.Failures {
			out = append(out, fl.ID)
		}
		return out
	}
	withMail, err := f.svc.Status(ctx, a, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(withMail); !slices.Contains(got, mailJob) || !slices.Contains(got, matchJob) || slices.Contains(got, spouseJob) {
		t.Fatalf("A with mail sees failures %v", got)
	}
	if withMail.SchemaVersion < 20270115010000 {
		t.Fatalf("schema version %d", withMail.SchemaVersion)
	}
	for _, fl := range withMail.Failures {
		if fl.ID == matchJob && (len(fl.Fix) != 2 || fl.Fix[0].Tool != ToolRetryJobs || fl.Fix[1].Tool != jobctl.ToolRunJob ||
			fl.Fix[1].Args["job"] != "finance.match_receipts") {
			t.Fatalf("fix hints %+v", fl.Fix)
		}
		if fl.ID == elsterJob && (len(fl.Fix) != 2 || fl.Fix[1].Args["job"] != "tax.refresh_elster") {
			t.Fatalf("elster fix hints with mail %+v", fl.Fix)
		}
	}
	noMail, err := f.svc.Status(ctx, a, "", false)
	if err != nil {
		t.Fatal(err)
	}
	// The ELSTER watcher's failure is shown (not a mail kind), but its run_job trigger reads mail:
	// only the retry is offered to a token without allow_mail.
	for _, fl := range noMail.Failures {
		if fl.ID == elsterJob && (len(fl.Fix) != 1 || fl.Fix[0].Tool != ToolRetryJobs) {
			t.Fatalf("elster fix hints without mail %+v", fl.Fix)
		}
	}
	if slices.Contains(ids(noMail), mailJob) || !noMail.MailHidden {
		t.Fatalf("A without mail sees the mail failure: %v", ids(noMail))
	}
	for _, q := range noMail.Queue {
		if q.Kind == "mail.sync_account" {
			t.Fatal("queue shows mail kinds without mail")
		}
	}
	for _, s := range noMail.Sources {
		if s.Key == SourceGmail {
			t.Fatal("sources show gmail without mail")
		}
	}
	// B sees neither A's mail nor A's other jobs.
	ob, err := f.svc.Status(ctx, b, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(ob); slices.Contains(got, mailJob) || slices.Contains(got, matchJob) || !slices.Contains(got, spouseJob) {
		t.Fatalf("B sees %v", got)
	}
	if !ob.Budget.Configured || ob.Budget.LimitUSD != 5 || ob.Budget.RemainingUSD != 3.5 || ob.Budget.Exhausted {
		t.Fatalf("budget %+v", ob.Budget)
	}
}

func TestRetryJobs(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a, b := f.hh.A, f.hh.B
	fin := now.Add(-time.Minute)
	failed := f.job(t, &a, "finance.match_receipts", "default", "discarded", &fin, now.Add(-2*time.Minute))
	spouseFailed := f.job(t, &b, "finance.match_receipts", "default", "discarded", &fin, now.Add(-2*time.Minute))
	system := f.job(t, nil, "fx.sync", "default", "discarded", &fin, now.Add(-2*time.Minute))
	mailFailed := f.job(t, &a, "mail.sync_account", "live_google", "discarded", &fin, now.Add(-2*time.Minute))
	scheduled := f.job(t, &a, "documents.extract", "llm_bulk", "scheduled", nil)
	spouseScheduled := f.job(t, &b, "documents.extract", "llm_bulk", "scheduled", nil)
	systemScheduled := f.job(t, nil, "fx.sync", "default", "scheduled", nil)
	bankScheduled := f.job(t, &a, "finance.sync_account", "bank", "scheduled", nil)

	status := func(out RetryOut) map[int64]string {
		m := map[int64]string{}
		for _, it := range out.Items {
			m[it.ID] = it.Status
		}
		return m
	}
	out, err := f.svc.RetryJobs(ctx, a, []int64{failed, spouseFailed, system, mailFailed}, "", "failed", false)
	if err != nil {
		t.Fatal(err)
	}
	got := status(out)
	if got[failed] != RetryQueued || got[system] != RetryQueued || got[spouseFailed] != RetryNotFound ||
		got[mailFailed] != RetryMailRefused {
		t.Fatalf("retry = %v", got)
	}
	if f.state(t, spouseFailed) != "discarded" || f.state(t, mailFailed) != "discarded" || f.state(t, failed) != "available" {
		t.Fatal("retry touched the wrong jobs")
	}
	// Run now: own scheduled jobs only, never system or the spouse's.
	// A bank sync waiting out a Retry-After is refused: run-now is for the LLM queues only.
	out, err = f.svc.RetryJobs(ctx, a, []int64{scheduled, spouseScheduled, systemScheduled, bankScheduled}, "", "scheduled", true)
	if err != nil {
		t.Fatal(err)
	}
	got = status(out)
	if got[scheduled] != RetryQueued || got[spouseScheduled] != RetryNotFound || got[systemScheduled] != RetryNotFound ||
		got[bankScheduled] != RetryRunNowRefused {
		t.Fatalf("run now = %v", got)
	}
	if out, err := f.svc.RetryJobs(ctx, a, nil, "finance.sync_account", "scheduled", true); err != nil ||
		status(out)[bankScheduled] != RetryRunNowRefused {
		t.Fatalf("run now by kind = %+v, %v", out, err)
	}
	if f.state(t, scheduled) != "available" || f.state(t, spouseScheduled) != "scheduled" || f.state(t, systemScheduled) != "scheduled" ||
		f.state(t, bankScheduled) != "scheduled" {
		t.Fatal("run now touched the wrong jobs")
	}
	// By kind; mail kinds need mail.
	if _, err := f.svc.RetryJobs(ctx, a, nil, "mail.sync_account", "failed", false); err == nil {
		t.Fatal("mail kind retried without mail")
	}
	out, err = f.svc.RetryJobs(ctx, a, nil, "mail.sync_account", "failed", true)
	if err != nil || status(out)[mailFailed] != RetryQueued {
		t.Fatalf("mail retry with mail = %+v, %v", out, err)
	}
	for _, bad := range []struct {
		ids   []int64
		kind  string
		state string
	}{{nil, "", "failed"}, {[]int64{1}, "x.y", "failed"}, {[]int64{1}, "", "running"}} {
		if _, err := f.svc.RetryJobs(ctx, a, bad.ids, bad.kind, bad.state, true); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestRunNowUniqueConflictIsAlreadyQueued(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a := f.hh.A
	waiting := f.job(t, &a, "documents.extract", "llm_bulk", "scheduled", nil)
	running := f.job(t, &a, "documents.extract", "llm_bulk", "available", nil)
	// Give both the same unique key, unique among available and scheduled jobs.
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE river_job SET unique_key = 'k'::bytea, unique_states = B'11110001'::bit(8)
			WHERE id = ANY($1)`, []int64{waiting, running})
		return err
	}); err != nil {
		t.Skipf("unique columns: %v", err)
	}
	out, err := f.svc.RetryJobs(ctx, a, []int64{waiting}, "", "scheduled", true)
	if err != nil || len(out.Items) != 1 || out.Items[0].Status != RetryAlreadyQueued {
		t.Fatalf("run now with a twin queued = %+v, %v", out, err)
	}
}

func TestStatusToolIsServed(t *testing.T) {
	f := newFixture(t, time.Now())
	ts, err := f.svc.Tools()
	if err != nil || len(ts) != 1 || ts[0].Name() != ToolSystemStatus || ts[0].Mutating() {
		t.Fatalf("tools = %v, %v", ts, err)
	}
	ops, err := f.svc.OpTools()
	if err != nil || len(ops) != 1 || ops[0].Name() != ToolRetryJobs {
		t.Fatalf("ops = %v, %v", ops, err)
	}
}

// Outbound integrations (shipments' carrier APIs) appear as reported; none is an empty list.
func TestSystemStatusIntegrations(t *testing.T) {
	f := newFixture(t, time.Now().UTC().Truncate(time.Second))
	ctx := t.Context()
	out, err := f.svc.Status(ctx, f.hh.A, "", false)
	if err != nil || out.Integrations == nil || len(out.Integrations) != 0 {
		t.Fatalf("without integrations: %+v %v", out.Integrations, err)
	}
	left := 240
	f.svc.integrations = func() []Integration {
		return []Integration{{Key: "shipments.dhl_api", State: "enabled", QuotaUsed: 10, QuotaLimit: 250, QuotaRemaining: &left}}
	}
	out, err = f.svc.Status(ctx, f.hh.A, "", false)
	if err != nil || len(out.Integrations) != 1 || out.Integrations[0].Key != "shipments.dhl_api" || *out.Integrations[0].QuotaRemaining != 240 {
		t.Fatalf("integrations = %+v %v", out.Integrations, err)
	}
}
