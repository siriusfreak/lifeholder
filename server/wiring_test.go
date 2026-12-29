package server

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1/taxextrasv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1/taxunterhaltv1connect"
	"github.com/siriusfreak/lifeholder/internal/dunning"
	"github.com/siriusfreak/lifeholder/internal/fees"
	"github.com/siriusfreak/lifeholder/internal/share"
	"github.com/siriusfreak/lifeholder/internal/tax"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// Every subject kind has exactly one facts provider: the pipelines compiler refuses a second one,
// which would stop the app at start.
func TestSubjectFactsOnePerKind(t *testing.T) {
	seen := map[string]bool{}
	for _, f := range subjectFacts(nil, nil) {
		k := f.SubjectKind()
		if seen[k] {
			t.Fatalf("second facts provider for %q", k)
		}
		seen[k] = true
	}
	for _, k := range []string{"shipment", "account", "transaction"} {
		if !seen[k] {
			t.Errorf("no facts provider for %q", k)
		}
	}
}

// The app is wired and started the way main does it with every module of the wave (recurring
// tasks, feed guard, notify, e-invoices, MCP, health): the module set, the event catalog, the
// pipelines compiler (facts providers, seeded rules) and the jobs all build, and the routes outside
// /api (/mcp, /ics) are mounted in front of the SPA.
func TestAppWiresAllModules(t *testing.T) {
	e := newE2E(t)
	names := e.app.modules.Names()
	for _, want := range []string{"identity", "documents", "mail", "drive", "finance", "invest", "shipments",
		"payroll", "calendar", "tax", "search", "agent", "pipelines", "tasks", "subscriptions", "health", "notify",
		"mcp", "receivables", "networth", "reports", "budget", "inventory", "cases", "prices", "dunning",
		"rent", "pension", "permits", "emergency", "cash", "fees", "share", "retention", "utilities"} {
		if !slices.Contains(names, want) {
			t.Errorf("module %s not in the set %v", want, names)
		}
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			t.Errorf("module %s wired twice", n)
		}
		seen[n] = true
	}

	get := func(method, path string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(e.ctx, method, e.srv.URL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	// Session-less routes answer themselves (an unknown token), not the SPA's index.html.
	if r := get(http.MethodPost, "/mcp"); r.StatusCode != http.StatusUnauthorized {
		t.Errorf("POST /mcp without a token: %d, want 401", r.StatusCode)
	}
	if r := get(http.MethodGet, "/ics/"+strings.Repeat("a", 43)+".ics"); r.StatusCode != http.StatusNotFound ||
		strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Errorf("GET /ics/<unknown>.ics: %d %s, want a 404 from the feed", r.StatusCode, r.Header.Get("Content-Type"))
	}
	// Share links (§9.45) answer with their own page and CSP, not the SPA.
	if r := get(http.MethodGet, "/share/"+strings.Repeat("a", 43)); r.StatusCode != http.StatusNotFound ||
		!strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'none'") {
		t.Errorf("GET /share/<unknown>: %d %q, want the share 404 page", r.StatusCode, r.Header.Get("Content-Security-Policy"))
	}
}

// Modules merged in parallel (wave b) must not register anything twice: every module's routes on
// one mux (ServeMux panics on a pattern registered twice), its job kinds in one collector (River
// refuses a second worker for a kind), its event kinds in one catalog, and each event handler once.
func TestWiringNoDuplicates(t *testing.T) {
	e := newE2E(t)
	mux := http.NewServeMux()
	for _, m := range e.app.modules.Modules() {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("module %s: a route registered twice: %v", m.Name(), r)
				}
			}()
			m.Routes(mux, nil)
		}()
	}
	if err := e.app.modules.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Errorf("job kinds: %v", err)
	}
	if _, err := e.app.modules.EventCatalog(); err != nil {
		t.Errorf("event kinds: %v", err)
	}
	// One resolver per subject kind (refs.NewRegistry refuses a second at start); the kinds the
	// merged modules resolve are all there, so a case can hold a dunning letter (§9.42/§9.44).
	for _, k := range []string{"case", "task", "dunning_letter", "document", "email"} {
		if !slices.Contains(e.app.refs.Kinds(), k) {
			t.Errorf("no refs resolver for %s in %v", k, e.app.refs.Kinds())
		}
	}
	seen := map[string]bool{}
	for _, n := range e.app.handlerNames {
		if seen[n] {
			t.Errorf("event handler %s wired twice", n)
		}
		seen[n] = true
	}
	for _, want := range []string{"receivables", "networth", "budget", "inventory", "dunning", "rent", "pension", "permits"} {
		found := false
		for n := range seen {
			if strings.Contains(n, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no event handler of %s in %v", want, e.app.handlerNames)
		}
	}
}

// The tax tracks merged in wave c (§9.34–§9.38) are all reachable: one procedure of each track is
// on the public RPC server (their REST twin is retired, ADR 0006 §6), and each refresh job kind is
// registered exactly once (a second worker for the kind is refused because the module already
// added one).
func TestWiringTaxTracks(t *testing.T) {
	e := newE2E(t)
	served := map[string]bool{}
	for spec := range e.app.rpc.Public.Specs() {
		served[spec.Procedure] = true
	}
	for _, p := range []string{
		taxextrasv1connect.NebenkostenServiceListTaxNebenkostenProcedure,
		taxunterhaltv1connect.UnterhaltServiceGetTaxUnterhaltProcedure,
		taxextrasv1connect.MedicalServiceGetTaxMedicalProcedure,
		taxextrasv1connect.MedicalServiceCreateTaxCareProcedure,
		taxbescheidv1connect.NoticeServiceListTaxNoticesProcedure,
		taxv1connect.TaxServiceSimulateTaxYearProcedure,
		taxtripsv1connect.TripServiceListTaxTripsProcedure,
	} {
		if !served[p] {
			t.Errorf("%s: not served", p)
		}
	}
	c := jobs.NewCollector()
	if err := e.app.modules.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	for kind, again := range map[string]func() error{
		"tax.unterhalt_refresh": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[tax.UnterhaltRefreshArgs]) error { return nil }))
		},
		"tax.trips_refresh": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[tax.TripsRefreshArgs]) error { return nil }))
		},
		"tax.notices_refresh": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[tax.NoticesRefreshArgs]) error { return nil }))
		},
		"tax.notices_refresh_all": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[tax.NoticesRefreshAllArgs]) error { return nil }))
		},
	} {
		if again() == nil {
			t.Errorf("job kind %s has no worker", kind)
		}
	}
}

// The modules merged in wave e (§9.42 dunning quality, §9.45 share, §9.46 fees, §9.47 split, §9.48
// cash) are all reachable on the one mux, their job kinds are registered exactly once (a second
// worker for a kind is refused), the fee audit listens for events once, and the public share link
// sits beside /ics outside /api.
func TestWiringWaveE(t *testing.T) {
	e := newE2E(t)
	mux := http.NewServeMux()
	for _, m := range e.app.modules.Modules() {
		m.Routes(mux, nil)
	}
	for _, r := range []struct{ method, path string }{
		{http.MethodGet, "/api/cash"},
		{http.MethodPost, "/api/cash/entries"},
		{http.MethodGet, "/api/cash/withdrawals"},
		{http.MethodGet, "/api/fees"},
		{http.MethodPost, "/api/fees/check"},
		{http.MethodGet, "/api/share/bundles"},
		{http.MethodGet, "/api/finance/transactions/00000000-0000-0000-0000-000000000001/split"},
		{http.MethodPut, "/api/finance/transactions/00000000-0000-0000-0000-000000000001/split/labels"},
		{http.MethodGet, "/api/dunning"},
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
	for kind, again := range map[string]func() error{
		"fees.audit": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[fees.RunArgs]) error { return nil }))
		},
		"fees.periodic": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[fees.PeriodicArgs]) error { return nil }))
		},
		"share.expire": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[share.ExpireArgs]) error { return nil }))
		},
		"share.periodic": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[share.PeriodicArgs]) error { return nil }))
		},
		"dunning.check": func() error {
			return river.AddWorkerSafely(c.Workers(), river.WorkFunc(func(context.Context, *river.Job[dunning.CheckArgs]) error { return nil }))
		},
	} {
		if again() == nil {
			t.Errorf("job kind %s has no worker", kind)
		}
	}
	n := 0
	for _, h := range e.app.handlerNames {
		if h == "fees" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("fees event handler wired %d times: %v", n, e.app.handlerNames)
	}
	pub := http.NewServeMux()
	e.app.publicRoutes(pub)
	for _, path := range []string{"/share/" + strings.Repeat("a", 43), "/ics/" + strings.Repeat("a", 43) + ".ics"} {
		req, _ := http.NewRequest(http.MethodGet, path, nil)
		if _, pattern := pub.Handler(req); pattern == "" {
			t.Errorf("GET %s: no public route", path)
		}
	}
	// The web page /share stays behind the login: no public pattern catches it.
	req, _ := http.NewRequest(http.MethodGet, "/share", nil)
	if _, pattern := pub.Handler(req); pattern != "" {
		t.Errorf("GET /share is public (%s)", pattern)
	}
}

type namedHandler string

func (h namedHandler) Name() string                                  { return string(h) }
func (namedHandler) HandleEvent(context.Context, events.Event) error { return nil }

func TestUniqueHandlers(t *testing.T) {
	if _, err := uniqueHandlers([]events.Handler{namedHandler("a"), namedHandler("b")}); err != nil {
		t.Fatal(err)
	}
	if _, err := uniqueHandlers([]events.Handler{namedHandler("a"), namedHandler("a")}); err == nil {
		t.Fatal("a handler wired twice passed")
	}
}
