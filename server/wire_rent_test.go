package server

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/rent"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// The rent module (§9.41) is in the set, its routes are mounted, its run's job kind is registered
// once and its event handler is wired.
func TestRentWired(t *testing.T) {
	e := newE2E(t)
	if !slices.Contains(e.app.modules.Names(), "rent") {
		t.Fatalf("rent not in %v", e.app.modules.Names())
	}
	if !slices.Contains(e.app.handlerNames, "rent") {
		t.Errorf("no rent handler in %v", e.app.handlerNames)
	}
	mux := http.NewServeMux()
	for _, m := range e.app.modules.Modules() {
		m.Routes(mux, nil)
	}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/rent"}, {http.MethodPost, "/api/rent/leases"},
		{http.MethodGet, "/api/rent/requests/00000000-0000-0000-0000-000000000001/letter"},
		{http.MethodGet, "/api/rent/statements/00000000-0000-0000-0000-000000000001/letter"},
	} {
		req, _ := http.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern == "" {
			t.Errorf("%s %s: no route", r.method, r.path)
		}
	}
	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[rent.CheckArgs]) error { return nil })) == nil {
		t.Error("rent.check has no worker")
	}
}
