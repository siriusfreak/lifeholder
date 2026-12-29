package moduletest_test

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/module/moduletest"
)

type aArgs struct{}

func (aArgs) Kind() string { return "a.sync" }

type foreignArgs struct{}

func (foreignArgs) Kind() string { return "gmail.label" }

type worker[T river.JobArgs] struct{ river.WorkerDefaults[T] }

func (worker[T]) Work(context.Context, *river.Job[T]) error { return nil }

// jobsModule registers the workers of its kinds.
type jobsModule struct {
	module.Base
	name    string
	foreign bool
}

func (m *jobsModule) Name() string                       { return m.name }
func (m *jobsModule) Routes(*http.ServeMux, httpx.Chain) {}
func (m *jobsModule) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, worker[aArgs]{}); err != nil {
		return err
	}
	if m.foreign {
		return jobs.AddWorker(r, worker[foreignArgs]{})
	}
	return nil
}

// recorder is a testing.TB that keeps the failures.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Errorf(format string, a ...any) { r.errs = append(r.errs, format) }
func (r *recorder) Helper()                        {}

func TestJobKinds(t *testing.T) {
	if got := moduletest.JobKinds(t, &jobsModule{name: "a", foreign: true}); !slices.Equal(got, []string{"a.sync", "gmail.label"}) {
		t.Fatalf("kinds = %v", got)
	}
	ok, _ := module.NewSet(&jobsModule{name: "a"})
	moduletest.CheckJobKinds(t, ok, nil)

	foreign, _ := module.NewSet(&jobsModule{name: "a", foreign: true})
	r := &recorder{TB: t}
	moduletest.CheckJobKinds(r, foreign, nil)
	if len(r.errs) != 1 {
		t.Fatalf("foreign kind: %d failures", len(r.errs))
	}
	r = &recorder{TB: t}
	moduletest.CheckJobKinds(r, foreign, map[string][]string{"a": {"gmail.label"}})
	if len(r.errs) != 0 {
		t.Fatalf("grandfathered kind failed: %v", r.errs)
	}
	r = &recorder{TB: t}
	moduletest.CheckJobKinds(r, ok, map[string][]string{"a": {"gmail.label"}})
	if len(r.errs) != 1 {
		t.Fatalf("stale grandfather entry: %d failures", len(r.errs))
	}
}

func TestOwnsJobKind(t *testing.T) {
	for _, tc := range []struct {
		module, kind string
		want         bool
	}{
		{"mail", "mail.sync_account", true},
		{"mail", "gmail.label", false},
		{"tax", "taxpurchases.backfill", false},
		{"tax", "tax.", false},
		{"documents", "document.extract", false},
	} {
		if got := module.OwnsJobKind(tc.module, tc.kind); got != tc.want {
			t.Errorf("OwnsJobKind(%q, %q) = %v", tc.module, tc.kind, got)
		}
	}
}
