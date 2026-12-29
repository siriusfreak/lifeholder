package server

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/fx"
	"github.com/siriusfreak/lifeholder/internal/history"
	"github.com/siriusfreak/lifeholder/internal/retention"
	"github.com/siriusfreak/lifeholder/internal/settle"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/internal/utilities"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// addAgain registers a second worker for an args type: River refuses it when the kind is taken, so
// a nil error means the module never registered the kind.
func addAgain[T river.JobArgs](c *jobs.Collector) error {
	return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[T]) error { return nil }))
}

// The tracks merged in wave f (§9.49–§9.51 paper, §9.52/§9.60 retention and utilities, §9.53/§9.58 fx
// and source health, §9.54/§9.59 settle-up and capture, §9.55 history, §9.56/§9.57 finance ops) are
// all wired once: every module is in the set, every route — the modules' and the hand-written
// documents bulk route — registers on one mux without a clash and answers, each new job kind has
// exactly one worker, each new event handler is wired once, and one facts provider stands per kind.
func TestWiringWaveF(t *testing.T) {
	e := newE2E(t)
	names := e.app.modules.Names()
	for _, want := range []string{"history", "fx", "syshealth", "retention", "utilities", "settle", "documents",
		"finance", "tax"} {
		if !slices.Contains(names, want) {
			t.Errorf("module %s not in the set %v", want, names)
		}
	}

	mux := http.NewServeMux()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("a route registered twice: %v", r)
			}
		}()
		for _, m := range e.app.modules.Modules() {
			m.Routes(mux, nil)
		}
		e.app.apiRoutes(mux, nil)
	}()
	const id = "00000000-0000-0000-0000-000000000001"
	for _, r := range []struct{ method, path string }{
		// §9.49–§9.51
		{http.MethodGet, "/api/documents/pdf-passwords"},
		{http.MethodPost, "/api/documents/" + id + "/pages/accept"},
		{http.MethodPost, "/api/documents/" + id + "/merge"},
		{http.MethodGet, "/api/documents/" + id + "/lineage"},
		// §9.52, §9.60
		{http.MethodGet, "/api/retention"},
		{http.MethodGet, "/api/utilities"},
		{http.MethodPost, "/api/utilities/contracts"},
		// §9.53, §9.58
		{http.MethodGet, "/api/fx/status"},
		{http.MethodGet, "/api/syshealth"},
		{http.MethodGet, "/api/syshealth/freshness"},
		// §9.54
		{http.MethodGet, "/api/settle"},
		// §9.55
		{http.MethodGet, "/api/history/runs"},
		{http.MethodGet, "/api/history/transactions/" + id},
		{http.MethodPost, "/api/history/runs/" + id + "/revert"},
		// §9.56, §9.57
		{http.MethodGet, "/api/finance/accounts/" + id + "/reconcile"},
		{http.MethodPost, "/api/finance/reconciliations"},
		{http.MethodPost, "/api/finance/transactions/" + id + "/unlock"},
		{http.MethodPost, "/api/finance/transactions/bulk"},
		{http.MethodPost, "/api/finance/bulk-runs/" + id + "/undo"},
		{http.MethodGet, "/api/finance/views"},
		{http.MethodPost, "/api/documents/bulk"},
		// §9.59: the capture endpoints the phone's outboxes replay with an Idempotency-Key.
		{http.MethodPost, "/api/documents"},
		{http.MethodPost, "/api/cash/entries"},
	} {
		req, _ := http.NewRequest(r.method, r.path, nil)
		if _, pattern := mux.Handler(req); pattern == "" {
			t.Errorf("%s %s: no route", r.method, r.path)
		}
	}
	for _, p := range []string{"/api/cash/entries", "/api/documents"} {
		if !slices.Contains(idempotentPaths, p) {
			t.Errorf("%s is not replayed by the Idempotency-Key middleware (%v)", p, idempotentPaths)
		}
	}

	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	for kind, again := range map[string]func() error{
		"documents.pages":            func() error { return addAgain[documents.PagesArgs](c) },
		"documents.epc":              func() error { return addAgain[documents.EPCArgs](c) },
		"documents.epc_periodic":     func() error { return addAgain[documents.EPCPeriodicArgs](c) },
		"retention.clear_location":   func() error { return addAgain[retention.ClearArgs](c) },
		"utilities.run":              func() error { return addAgain[utilities.RunArgs](c) },
		"utilities.periodic":         func() error { return addAgain[utilities.PeriodicArgs](c) },
		"utilities.letter":           func() error { return addAgain[utilities.LetterArgs](c) },
		"utilities.letters_backfill": func() error { return addAgain[utilities.LettersBackfillArgs](c) },
		"utilities.letters_start":    func() error { return addAgain[utilities.LettersStartArgs](c) },
		"fx.sync":                    func() error { return addAgain[fx.SyncArgs](c) },
		"syshealth.scan":             func() error { return addAgain[syshealth.ScanArgs](c) },
		"syshealth.periodic":         func() error { return addAgain[syshealth.PeriodicArgs](c) },
		"settle.run":                 func() error { return addAgain[settle.RunArgs](c) },
		"settle.periodic":            func() error { return addAgain[settle.PeriodicArgs](c) },
		"history.prune":              func() error { return addAgain[history.PruneArgs](c) },
		"history.periodic":           func() error { return addAgain[history.PeriodicArgs](c) },
		"tax.filed_guard":            func() error { return addAgain[tax.FiledGuardArgs](c) },
		"tax.filed_guard_all":        func() error { return addAgain[tax.FiledGuardAllArgs](c) },
	} {
		if again() == nil {
			t.Errorf("job kind %s has no worker", kind)
		}
	}
	if _, err := e.app.modules.EventCatalog(); err != nil {
		t.Errorf("event kinds: %v", err)
	}

	count := map[string]int{}
	for _, h := range e.app.handlerNames {
		count[h]++
	}
	for _, want := range []string{"utilities", "settle", "tax_filed_guard"} {
		if count[want] != 1 {
			t.Errorf("event handler %s wired %d times: %v", want, count[want], e.app.handlerNames)
		}
	}
	for h, n := range count {
		if n > 1 {
			t.Errorf("event handler %s wired %d times", h, n)
		}
	}

	facts := map[string]int{}
	for _, f := range subjectFacts(nil, nil) {
		facts[f.SubjectKind()]++
	}
	for k, n := range facts {
		if n != 1 {
			t.Errorf("%d facts providers for %q", n, k)
		}
	}
}
