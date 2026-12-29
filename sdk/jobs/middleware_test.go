package jobs

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestScopeMiddleware(t *testing.T) {
	u, h := uuid.New(), uuid.New()
	tests := []struct {
		name       string
		args       string
		wantScope  bool
		wantCancel bool
	}{
		{"scoped", fmt.Sprintf(`{"user_id":%q,"household_id":%q,"event_id":"x"}`, u, h), true, false},
		{"unscoped", `{"event_id":"x"}`, false, false},
		{"half scope", fmt.Sprintf(`{"user_id":%q}`, u), false, true},
		{"nil ids", fmt.Sprintf(`{"user_id":%q,"household_id":%q}`, uuid.Nil, h), false, true},
		{"bad json", `{`, false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ran := false
			err := (&ScopeMiddleware{}).Work(context.Background(), &rivertype.JobRow{ID: 9, Kind: "test.tick", EncodedArgs: []byte(tc.args)}, func(ctx context.Context) error {
				ran = true
				if a, ok := history.From(ctx); !ok || a.Kind != history.Pipeline || a.RunID != history.JobRun(9) {
					t.Fatalf("history actor = %+v, %v", a, ok)
				}
				s, ok := scope.From(ctx)
				if ok != tc.wantScope {
					t.Fatalf("scope present = %v", ok)
				}
				if ok && (s.UserID != u || s.HouseholdID != h) {
					t.Fatalf("scope = %+v", s)
				}
				return nil
			})
			var cancel *rivertype.JobCancelError
			if tc.wantCancel != errors.As(err, &cancel) || ran == tc.wantCancel {
				t.Fatalf("err = %v ran = %v", err, ran)
			}
		})
	}
}

func TestRedact(t *testing.T) {
	secret := "Subject: Steuerbescheid 2025 for anna@example.test IBAN DE89"
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"plain", errors.New(secret), "error (*errors.errorString)"},
		{"wrapped", fmt.Errorf("parse %s: %w", secret, errors.New(secret)), "error (*errors.errorString)"},
		{"safe", Safe("gmail history expired", errors.New(secret)), "gmail history expired"},
		{"pg", fmt.Errorf("x %s: %w", secret, &pgconn.PgError{Code: "23505", Message: secret}), "postgres error 23505"},
		{"pg constraint", &pgconn.PgError{Code: "23514", Message: secret, Detail: secret, ConstraintName: "t_c_check"},
			"postgres error 23514 t_c_check"},
		{"safe pg", Safe("refresh failed", fmt.Errorf("upsert %s: %w", secret,
			&pgconn.PgError{Code: "23514", Message: secret, Detail: secret, TableName: "t", ConstraintName: "t_c_check"})),
			"refresh failed (postgres 23514 t_c_check)"},
		{"safe timeout", Safe("refresh failed", fmt.Errorf("%s: %w", secret, context.DeadlineExceeded)), "refresh failed (timeout)"},
		{"safe nested", Safe("extraction failed", fmt.Errorf("%s: %w", secret, Safe("read document file", &os.PathError{Op: "open", Path: secret, Err: errors.New(secret)}))),
			"extraction failed (read document file: *fs.PathError)"},
		{"safe typed", Safe("sync failed", fmt.Errorf("%s: %w", secret, &os.PathError{Op: "open", Path: secret, Err: os.ErrNotExist})),
			"sync failed (*fs.PathError)"},
		{"safe plain", Safe("sync failed", fmt.Errorf("%s: %w", secret, errors.New(secret))), "sync failed"},
		{"timeout", fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), "timeout"},
		{"canceled", context.Canceled, "canceled"},
		// errors.Join of a sentinel and its cause: the cause's type, not *errors.joinError.
		{"joined", errors.Join(errors.New(secret), &os.PathError{Op: "open", Path: secret, Err: os.ErrNotExist}),
			"error (*fs.PathError)"},
		{"joined plain", errors.Join(errors.New(secret), errors.New(secret)), "error (*errors.errorString)"},
		{"safe joined", Safe("calendar_needs_reauth", errors.Join(errors.New(secret), &os.PathError{Op: "open", Path: secret})),
			"calendar_needs_reauth (*fs.PathError)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.err)
			if got.Error() != tc.want || strings.Contains(got.Error(), "anna") {
				t.Fatalf("Redact = %q, want %q", got, tc.want)
			}
			if !errors.Is(got, tc.err) {
				t.Fatal("redacted error lost its chain")
			}
		})
	}
}

func TestRedactMiddleware(t *testing.T) {
	m := &RedactMiddleware{}
	job := &rivertype.JobRow{ID: 1, Kind: "k"}
	secret := errors.New("anna@example.test")

	err := m.Work(context.Background(), job, func(context.Context) error { return secret })
	if strings.Contains(err.Error(), "anna") {
		t.Fatalf("not redacted: %v", err)
	}
	err = m.Work(context.Background(), job, func(context.Context) error { return river.JobCancel(secret) })
	var cancel *rivertype.JobCancelError
	if !errors.As(err, &cancel) || strings.Contains(err.Error(), "anna") {
		t.Fatalf("cancel: %v", err)
	}
	snooze := river.JobSnooze(time.Minute)
	if err := m.Work(context.Background(), job, func(context.Context) error { return snooze }); err != snooze {
		t.Fatalf("snooze changed: %v", err)
	}
	if err := m.Work(context.Background(), job, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

type fakeBudget struct {
	over bool
	err  error
}

func (f fakeBudget) Exceeded(context.Context) (bool, time.Duration, error) {
	return f.over, 2 * time.Hour, f.err
}

func TestBudgetMiddleware(t *testing.T) {
	tests := []struct {
		name       string
		queue      string
		budget     fakeBudget
		wantRun    bool
		wantSnooze bool
	}{
		{"llm under budget", QueueLLMBulk, fakeBudget{}, true, false},
		{"llm over budget", QueueLLMLive, fakeBudget{over: true}, false, true},
		{"other queue ignores budget", QueueBank, fakeBudget{over: true}, true, false},
		{"check fails", QueueLLMLive, fakeBudget{err: errors.New("x")}, false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ran := false
			m := &BudgetMiddleware{Checker: tc.budget, Queues: LLMQueues}
			err := m.Work(context.Background(), &rivertype.JobRow{Queue: tc.queue}, func(context.Context) error { ran = true; return nil })
			var snooze *rivertype.JobSnoozeError
			if ran != tc.wantRun || errors.As(err, &snooze) != tc.wantSnooze {
				t.Fatalf("ran=%v err=%v", ran, err)
			}
		})
	}
}

func TestMetricsMiddleware(t *testing.T) {
	m := observability.NewJobMetrics(observability.NewRegistry())
	mw := &MetricsMiddleware{Metrics: m}
	job := &rivertype.JobRow{Kind: "k", Queue: QueueDefault}
	for _, err := range []error{nil, errors.New("x"), river.JobSnooze(time.Second), river.JobCancel(errors.New("y"))} {
		_ = mw.Work(context.Background(), job, func(context.Context) error { return err })
	}
	for _, outcome := range []string{"ok", "error", "snoozed", "cancelled"} {
		if got := testutil.ToFloat64(m.Worked.WithLabelValues("k", QueueDefault, outcome)); got != 1 {
			t.Errorf("%s = %v", outcome, got)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Duration
	}{
		{"", 0},
		{"120", 2 * time.Minute},
		{"-5", 0},
		{now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{now.Add(-time.Minute).Format(http.TimeFormat), 0},
		{"soon", 0},
	}
	for _, tc := range tests {
		if got := ParseRetryAfter(tc.in, now); got != tc.want {
			t.Errorf("ParseRetryAfter(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	resp := &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"30"}}}
	err := RateLimitFromResponse("enablebanking", resp, now)
	var snooze *rivertype.JobSnoozeError
	if !errors.As(SnoozeOnRateLimit(fmt.Errorf("sync: %w", err), time.Hour), &snooze) || snooze.Duration != 30*time.Second {
		t.Fatalf("snooze = %+v", snooze)
	}
	if !errors.As(SnoozeOnRateLimit(&RateLimitError{Service: "gmail"}, time.Hour), &snooze) || snooze.Duration != time.Hour {
		t.Fatalf("fallback snooze = %+v", snooze)
	}
	if RateLimitFromResponse("x", &http.Response{StatusCode: 500}, now) != nil {
		t.Fatal("500 treated as rate limit")
	}
	plain := errors.New("boom")
	if SnoozeOnRateLimit(plain, time.Hour) != plain {
		t.Fatal("non rate-limit error changed")
	}
}

type fakeStopper struct {
	stopErr     error
	stopCalls   int
	cancelCalls int
}

func (f *fakeStopper) Stop(ctx context.Context) error {
	f.stopCalls++
	if f.stopErr != nil {
		<-ctx.Done()
		return f.stopErr
	}
	return nil
}

func (f *fakeStopper) StopAndCancel(ctx context.Context) error {
	f.cancelCalls++
	return nil
}

func TestShutdown(t *testing.T) {
	ok := &fakeStopper{}
	if err := Shutdown(context.Background(), ok, time.Second, time.Second); err != nil || ok.cancelCalls != 0 {
		t.Fatalf("graceful: %v %+v", err, ok)
	}
	slow := &fakeStopper{stopErr: context.DeadlineExceeded}
	if err := Shutdown(context.Background(), slow, 10*time.Millisecond, time.Second); err != nil || slow.cancelCalls != 1 {
		t.Fatalf("hard: %v %+v", err, slow)
	}
}

type args struct {
	ScopedArgs
	X int `json:"x"`
}

func (args) Kind() string { return "test.args" }

type worker struct{ river.WorkerDefaults[args] }

func (worker) Work(context.Context, *river.Job[args]) error { return nil }

func TestCollector(t *testing.T) {
	c := NewCollector()
	if err := AddWorker(c, &worker{}); err != nil {
		t.Fatal(err)
	}
	if err := AddWorker(c, &worker{}); err == nil {
		t.Fatal("duplicate worker accepted")
	}
	c.AddPeriodic(river.NewPeriodicJob(river.PeriodicInterval(time.Hour), func() (river.JobArgs, *river.InsertOpts) { return args{}, nil }, nil))
	cfg := RiverConfig(ClientConfig{}, c)
	if len(cfg.PeriodicJobs) != 1 || cfg.Workers == nil || cfg.CompletedJobRetentionPeriod != 24*time.Hour ||
		cfg.RescueStuckJobsAfter != 15*time.Minute || len(cfg.Queues) != 8 {
		t.Fatalf("config = %+v", cfg)
	}
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if Scoped(s).Scope() != s {
		t.Fatal("ScopedArgs round trip")
	}
}
