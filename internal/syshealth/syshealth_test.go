package syshealth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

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

type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	if _, ok := f.tasks[k]; ok {
		return uuid.New(), false, nil
	}
	f.tasks[k] = t
	return uuid.New(), true, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	if _, ok := f.tasks[k]; ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

func (f *fakeTasks) open(s scope.Scope) []tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasksport.NewTask
	for k, t := range f.tasks {
		if strings.HasPrefix(k, s.UserID.String()+"|") && !f.closed[k] {
			out = append(out, t)
		}
	}
	return out
}

type fakeLLM struct{ today float64 }

func (f fakeLLM) SpentToday(context.Context) float64 { return f.today }
func (f fakeLLM) LimitUSD() float64                  { return 5 }
func (f fakeLLM) SpentOn(_ context.Context, day string) (float64, error) {
	return 0.25, nil
}

type fakeFeed struct{ hs []finport.AccountHealth }

func (f fakeFeed) AccountHealth(context.Context, scope.Scope) ([]finport.AccountHealth, error) {
	return f.hs, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	clock *clock.Fake
	svc   *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Tasks: f.tasks,
		LLM: fakeLLM{today: 1.5}, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

// defaultAccount is the account of a member's job unless the test names one.
var defaultAccount = uuid.MustParse("00000000-0000-4000-8000-000000000001")

// job inserts a river_job row: owner nil = an unscoped system job (no account); errs are the
// failed attempts.
func (f *fixture) job(t *testing.T, owner *scope.Scope, kind, queue, state string, finalized *time.Time, errs ...time.Time) int64 {
	t.Helper()
	return f.jobOn(t, owner, defaultAccount, kind, queue, state, finalized, errs...)
}

// jobOn is job for one account of the member.
func (f *fixture) jobOn(t *testing.T, owner *scope.Scope, account uuid.UUID, kind, queue, state string, finalized *time.Time,
	errs ...time.Time) int64 {
	t.Helper()
	args := map[string]any{}
	if owner != nil {
		args["user_id"], args["household_id"], args["account_id"] = owner.UserID, owner.HouseholdID, account
	}
	rawArgs, _ := json.Marshal(args)
	var errJSON []string
	for i, at := range errs {
		b, _ := json.Marshal(map[string]any{"at": at, "attempt": i + 1, "error": "error (*url.Error)",
			"trace": "secret stack with mail subject"})
		errJSON = append(errJSON, string(b))
	}
	var id int64
	err := f.db.Unscoped(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO river_job (args, kind, queue, state, attempt, max_attempts, errors,
				finalized_at, attempted_at)
			VALUES ($1, $2, $3, $4::river_job_state, $5, 3, $6::jsonb[], $7, now()) RETURNING id`,
			rawArgs, kind, queue, state, max(len(errs), 1), errJSON, finalized).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func source(o Overview, key string) (SourceHealth, bool) {
	for _, s := range o.Sources {
		if s.Key == key {
			return s, true
		}
	}
	return SourceHealth{}, false
}

func TestOwnerSeesOwnFailureSpouseDoesNot(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a, b := f.hh.A, f.hh.B
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	fin := ago(5)
	// A's Gmail token is revoked: three failed attempts, discarded.
	gmailJob := f.job(t, &a, "mail.sync_account", "live_google", "discarded", &fin, ago(30), ago(20), ago(5))
	// B's bank sync works.
	f.job(t, &b, "finance.sync_user", "bank", "completed", &fin)
	// The ECB sync (unscoped) failed once and is retrying.
	ecbJob := f.job(t, nil, "fx.sync", "default", "retryable", nil, ago(10))

	oa, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	g, ok := source(oa, SourceGmail)
	if !ok || g.Status != StatusFailing || g.Failures != 3 || g.LastError != "error (*url.Error)" {
		t.Fatalf("A's gmail %+v", g)
	}
	if _, ok := source(oa, SourceBank); ok {
		t.Error("A sees B's bank job")
	}
	if e, ok := source(oa, SourceECB); !ok || e.Status != StatusFailing {
		t.Errorf("A's ECB %+v", e)
	}
	if len(oa.FailedJobs) != 2 {
		t.Fatalf("A's failed jobs %+v", oa.FailedJobs)
	}
	if !oa.LLM.Configured || oa.LLM.SpentToday != 1.5 || oa.LLM.LimitUSD != 5 || len(oa.LLM.Days) != llmDays ||
		oa.LLM.Days[llmDays-1].USD != 1.5 {
		t.Errorf("llm %+v", oa.LLM)
	}

	ob, err := f.svc.Overview(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := source(ob, SourceGmail); ok {
		t.Fatal("B sees A's Gmail failure")
	}
	if bk, ok := source(ob, SourceBank); !ok || bk.Status != StatusOK {
		t.Errorf("B's bank %+v", bk)
	}
	for _, j := range ob.FailedJobs {
		if j.ID == gmailJob {
			t.Fatal("B lists A's failed job")
		}
	}

	// Retry: A may retry her own job and the system job; B may not retry A's.
	if err := f.svc.Retry(ctx, b, gmailJob); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B retried A's job: %v", err)
	}
	if err := f.svc.Retry(ctx, a, gmailJob); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Retry(ctx, b, ecbJob); err != nil {
		t.Fatal(err)
	}
	var state string
	var maxAttempts int
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT state::text, max_attempts FROM river_job WHERE id = $1`, gmailJob).Scan(&state, &maxAttempts)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "available" || maxAttempts != 4 {
		t.Fatalf("retried job %s %d", state, maxAttempts)
	}
	if err := f.svc.Retry(ctx, a, gmailJob); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a queued job retried again: %v", err)
	}
}

func TestScanAlertsAfterRepeatedFailuresAndClears(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a, b := f.hh.A, f.hh.B
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	ok := ago(120)
	f.job(t, &a, "invest.ibkr_sync", "default", "completed", &ok)
	fin := ago(1)
	f.job(t, &a, "invest.ibkr_sync", "default", "discarded", &fin, ago(60), ago(30), ago(1))

	res, err := f.svc.Scan(ctx, a)
	if err != nil || res.Alerted != 1 || res.Changed != 1 {
		t.Fatalf("scan %+v %v", res, err)
	}
	open := f.tasks.open(a)
	if len(open) != 1 || !strings.Contains(open[0].Title, "Interactive Brokers") || open[0].Visibility != scope.Private ||
		strings.Contains(open[0].Notes, "secret") {
		t.Fatalf("to-dos %+v", open)
	}
	if len(f.tasks.open(b)) != 0 {
		t.Fatal("B got A's alert")
	}
	// A second scan raises nothing new; B's scan sees nothing of A's.
	if res, err := f.svc.Scan(ctx, a); err != nil || res.Alerted != 0 || res.Changed != 0 {
		t.Fatalf("second scan %+v %v", res, err)
	}
	if res, err := f.svc.Scan(ctx, b); err != nil || res.Kinds != 0 {
		t.Fatalf("B's scan %+v %v", res, err)
	}
	// The remembered row outlives River's retention: the jobs go, the failure stays.
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM river_job`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	o, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := source(o, SourceIBKR); !ok || s.Status != StatusFailing || !s.Alerted || s.LastSuccessAt == nil {
		t.Fatalf("remembered %+v", s)
	}
	// It works again: the to-do closes.
	done := now
	f.job(t, &a, "invest.ibkr_sync", "default", "completed", &done)
	res, err = f.svc.Scan(ctx, a)
	if err != nil || res.Cleared != 1 {
		t.Fatalf("recovery scan %+v %v", res, err)
	}
	if len(f.tasks.open(a)) != 0 {
		t.Fatal("the to-do stayed open")
	}
	fr, err := f.svc.Freshness(ctx, a)
	if err != nil || len(fr) != 1 || fr[0].Source != SourceIBKR || fr[0].Status != StatusOK {
		t.Fatalf("freshness %+v %v", fr, err)
	}
}

func TestMergeKindsCountsFailuresSinceSuccess(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	succ := at(10)
	rows := []jobRow{
		{Kind: "drive.sync", State: "completed", FinalizedAt: &succ},
		{Kind: "drive.sync", State: "discarded", Errors: []attemptError{{At: at(5), Error: "old"}, {At: at(20), Error: "timeout"}}},
		{Kind: "documents.extract", Queue: "llm_bulk", State: "retryable", Errors: []attemptError{{At: at(1), Error: "x"}}},
	}
	k := mergeKinds(nil, rows, at(30))
	d := k["drive.sync"]
	if d.Source != SourceDrive || d.Failures != 1 || d.LastError != "timeout" || !d.failing() {
		t.Fatalf("drive %+v", d)
	}
	if k["documents.extract"].Source != SourceLLM {
		t.Fatalf("llm %+v", k["documents.extract"])
	}
	// The remembered count holds while no success came, even when River forgot older attempts.
	stored := map[string]KindHealth{"drive.sync": {Kind: "drive.sync", Source: SourceDrive, LastSuccessAt: &succ,
		LastFailureAt: ptr(at(20)), Failures: 4, LastError: "timeout", Subjects: map[string]SubjectHealth{
			"": {LastSuccessAt: &succ, LastFailureAt: ptr(at(20)), Failures: 4, LastError: "timeout"}}}}
	if got := mergeKinds(stored, rows[1:2], at(30))["drive.sync"]; got.Failures != 4 {
		t.Fatalf("remembered failures %+v", got)
	}
	srcs := aggregate(k, nil, []finport.AccountHealth{{Status: finport.HealthStale}}, at(30))
	if len(srcs) != 3 || srcs[0].Key != SourceDrive || srcs[1].Key != SourceBank || srcs[1].Status != StatusStale {
		t.Fatalf("sources %+v", srcs)
	}
}

func ptr(t time.Time) *time.Time { return &t }

// Review finding 1: a household-wide fan-out job (unscoped) neither keeps a member's own source
// fresh nor shows (or alerts) that source to a spouse who has no such connection.
func TestFanOutJobsDoNotStandInForMemberSources(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a, b := f.hh.A, f.hh.B
	old, recent := now.Add(-5*24*time.Hour), now.Add(-5*time.Minute)
	f.job(t, &a, "mail.sync_account", "live_google", "completed", &old)
	f.job(t, nil, "mail.sync_all", "default", "completed", &recent)
	for i := range 3 {
		fin := now.Add(-time.Duration(30-i) * time.Minute)
		f.job(t, nil, "drive.poll", "default", "discarded", &fin, fin)
	}

	oa, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := source(oa, SourceGmail); !ok || g.Status != StatusStale || !g.LastSuccessAt.Equal(old) {
		t.Fatalf("A's gmail kept fresh by the fan-out: %+v", g)
	}
	ob, err := f.svc.Overview(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{SourceGmail, SourceDrive} {
		if s, ok := source(ob, key); ok {
			t.Fatalf("B without a connection sees %s: %+v", key, s)
		}
	}
	if j, ok := source(ob, SourceJobs); !ok || j.Status != StatusFailing {
		t.Fatalf("the failing fan-out is a background job: %+v", j)
	}
	for _, sc := range []scope.Scope{a, b} {
		if res, err := f.svc.Scan(ctx, sc); err != nil || res.Alerted != 0 {
			t.Fatalf("scan %+v %v", res, err)
		}
		if len(f.tasks.open(sc)) != 0 {
			t.Fatal("a fan-out failure raised a source to-do")
		}
	}
}

// Review finding 2: failures count per account. Account B's discarded sync is not hidden by
// account A succeeding afterwards, and A's later successes (in any order) raise no second to-do.
func TestOneFailingAccountIsNotHiddenByAnother(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a := f.hh.A
	acctA, acctB := uuid.New(), uuid.New()
	ago := func(m int) time.Time { return now.Add(-time.Duration(m) * time.Minute) }
	failed := ago(60)
	f.jobOn(t, &a, acctB, "finance.sync_account", "bank", "discarded", &failed, ago(70), ago(65), ago(60))
	okA := ago(59)
	f.jobOn(t, &a, acctA, "finance.sync_account", "bank", "completed", &okA)

	o, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := source(o, SourceBank); !ok || s.Status != StatusFailing || s.Failures != 3 {
		t.Fatalf("bank %+v", s)
	}
	for cycle := range 4 {
		res, err := f.svc.Scan(ctx, a)
		if err != nil {
			t.Fatal(err)
		}
		if cycle == 0 && res.Alerted != 1 {
			t.Fatalf("first scan %+v", res)
		}
		if cycle > 0 && (res.Alerted != 0 || res.Cleared != 0) {
			t.Fatalf("cycle %d flipped: %+v", cycle, res)
		}
		// A syncs again, then B fails again: the order varies run to run.
		fin := ago(50 - 10*cycle)
		f.jobOn(t, &a, acctA, "finance.sync_account", "bank", "completed", &fin)
		failB := fin.Add(-time.Minute)
		f.jobOn(t, &a, acctB, "finance.sync_account", "bank", "discarded", &failB, failB)
	}
	f.tasks.mu.Lock()
	created := len(f.tasks.tasks)
	f.tasks.mu.Unlock()
	if created != 1 {
		t.Fatalf("%d to-dos for one failing episode", created)
	}
	// B recovers: the to-do closes.
	fin := now
	f.jobOn(t, &a, acctB, "finance.sync_account", "bank", "completed", &fin)
	if res, err := f.svc.Scan(ctx, a); err != nil || res.Cleared != 1 {
		t.Fatalf("recovery %+v %v", res, err)
	}
}

func countUpdated(t *testing.T, f *fixture) int {
	t.Helper()
	var n int
	if err := f.db.InScope(t.Context(), f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(t.Context(), `SELECT count(*) FROM events WHERE kind = $1`, KindUpdated).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Review finding 5: a scan whose only news is a periodic system job finishing again neither
// rewrites rows nor refreshes the page.
func TestScanIsQuietWhenNothingChanged(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a := f.hh.A
	fin := now.Add(-20 * time.Minute)
	f.job(t, nil, "events.dispatch", "default", "completed", &fin)
	f.job(t, &a, "invest.ibkr_sync", "default", "completed", &fin)
	if res, err := f.svc.Scan(ctx, a); err != nil || res.Changed != 2 {
		t.Fatalf("first scan %+v %v", res, err)
	}
	published := countUpdated(t, f)
	if published != 1 {
		t.Fatalf("first scan published %d", published)
	}
	for _, m := range []int{15, 5} {
		later := now.Add(-time.Duration(m) * time.Minute)
		f.job(t, nil, "events.dispatch", "default", "completed", &later)
		res, err := f.svc.Scan(ctx, a)
		if err != nil || res.Changed != 0 {
			t.Fatalf("quiet scan %+v %v", res, err)
		}
	}
	if n := countUpdated(t, f); n != published {
		t.Fatalf("quiet scans published %d more", n-published)
	}
	// A failure is news.
	f.job(t, &a, "invest.ibkr_sync", "default", "retryable", nil, now)
	if res, err := f.svc.Scan(ctx, a); err != nil || res.Changed != 1 {
		t.Fatalf("failure scan %+v %v", res, err)
	}
	if n := countUpdated(t, f); n != published+1 {
		t.Fatalf("a failure published %d", n-published)
	}
}

// Review finding 6: a burst of one kind (more rows than the old global cap) does not push another
// kind's failure out of view, and the LLM error rate counts every job, not a sample.
func TestBurstDoesNotHideOtherKinds(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	f := newFixture(t, now)
	ctx := t.Context()
	a := f.hh.A
	fin := now.Add(-2 * time.Hour)
	f.job(t, &a, "drive.sync", "default", "discarded", &fin, fin.Add(-2*time.Minute), fin.Add(-time.Minute), fin)
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO river_job (args, kind, queue, state, attempt, max_attempts, finalized_at, attempted_at)
			SELECT jsonb_build_object('user_id', $1::text, 'household_id', $2::text), 'search.embed', 'default',
			       'completed', 1, 3, now() - interval '1 minute', now()
			  FROM generate_series(1, 5100)`, a.UserID, a.HouseholdID)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO river_job (args, kind, queue, state, attempt, max_attempts, finalized_at, attempted_at)
			SELECT jsonb_build_object('user_id', $1::text, 'household_id', $2::text), 'documents.extract', 'llm_bulk',
			       'completed', 1, 3, now() - interval '1 minute', now()
			  FROM generate_series(1, 40)`, a.UserID, a.HouseholdID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	o, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := source(o, SourceDrive); !ok || s.Status != StatusFailing || s.Failures != 3 {
		t.Fatalf("drive %+v", s)
	}
	if o.LLM.Calls != 40 || o.LLM.Errors != 0 {
		t.Fatalf("llm %+v", o.LLM)
	}
}

var _ = fakeFeed{}

// The remembered rows and alerts are the member's own and private only (§9.1).
func TestTablesArePrivate(t *testing.T) {
	d := dbtest.New(t)
	for _, tc := range []struct{ insert, read string }{
		{`INSERT INTO syshealth_kinds (owner_id, household_id, visibility, kind, source) VALUES ($1, $2, $3, $4, 'gmail') RETURNING id`,
			`SELECT count(*) FROM syshealth_kinds WHERE id = $1`},
		{`INSERT INTO syshealth_alerts (owner_id, household_id, visibility, source, task_key) VALUES ($1, $2, $3, $4, 'k') RETURNING id`,
			`SELECT count(*) FROM syshealth_alerts WHERE id = $1`},
	} {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, tc.insert, s.UserID, s.HouseholdID, string(v), "k"+uuid.NewString()[:8]).Scan(&id)
			return id, err
		}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, tc.read, id).Scan(&n)
			return n > 0, err
		}, dbtest.PrivateOnly())
	}
}
