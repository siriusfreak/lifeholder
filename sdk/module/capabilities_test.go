package module_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

type namedHandler string

func (h namedHandler) Name() string                                  { return string(h) }
func (namedHandler) HandleEvent(context.Context, events.Event) error { return nil }

// capModule is a module with every capability of ADR 0002 §1 it is given.
type capModule struct {
	module.Base
	name     string
	handlers []events.Handler
}

func (m *capModule) Name() string                       { return m.name }
func (m *capModule) Routes(*http.ServeMux, httpx.Chain) {}

// handlerModule implements EventHandlerProvider; capModule does not.
type handlerModule struct{ capModule }

func (m *handlerModule) EventHandlers() []events.Handler { return m.handlers }

func names(hs []events.Handler) []string {
	var out []string
	for _, h := range hs {
		out = append(out, h.Name())
	}
	return out
}

func TestEventHandlersInModuleOrder(t *testing.T) {
	s, err := module.NewSet(
		&handlerModule{capModule{name: "a", handlers: []events.Handler{namedHandler("a1"), nil, namedHandler("a2")}}},
		&capModule{name: "b"},
		&capModule{name: "c"},
		&handlerModule{capModule{name: "d", handlers: []events.Handler{namedHandler("d")}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	// c's package does not implement the capability yet: the root supplies it.
	if err := s.Supply(module.Legacy{Module: "c", Value: module.Handlers{namedHandler("c"), nil}}); err != nil {
		t.Fatal(err)
	}
	hs, err := s.EventHandlers()
	if err != nil {
		t.Fatal(err)
	}
	if got := names(hs); !slices.Equal(got, []string{"a1", "a2", "c", "d"}) {
		t.Fatalf("handlers = %v", got)
	}
}

func TestEventHandlersRefuseDuplicates(t *testing.T) {
	s, _ := module.NewSet(
		&handlerModule{capModule{name: "a", handlers: []events.Handler{namedHandler("x")}}},
		&handlerModule{capModule{name: "b", handlers: []events.Handler{namedHandler("x")}}},
	)
	if _, err := s.EventHandlers(); err == nil || !strings.Contains(err.Error(), "module b") || !strings.Contains(err.Error(), "module a") {
		t.Fatalf("duplicate handler = %v", err)
	}
	same, _ := module.NewSet(&handlerModule{capModule{name: "a", handlers: []events.Handler{namedHandler("x"), namedHandler("x")}}})
	if _, err := same.EventHandlers(); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("handler twice in one module = %v", err)
	}
}

func TestSupplyAndCapabilities(t *testing.T) {
	s, _ := module.NewSet(&handlerModule{capModule{name: "a"}}, &capModule{name: "b"})
	if err := s.Supply(module.Legacy{Module: "zz", Value: module.Handlers{}}); err == nil {
		t.Error("legacy entry for a module outside the set accepted")
	}
	if err := s.Supply(module.Legacy{Module: "b"}); err == nil {
		t.Error("legacy entry without a value accepted")
	}
	// A module that implements the capability itself and keeps a legacy entry: the entry was
	// forgotten when the capability moved into the package.
	if err := s.Supply(module.Legacy{Module: "a", Value: module.Handlers{namedHandler("old")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := module.Capabilities[module.EventHandlerProvider](s); err == nil || !strings.Contains(err.Error(), "supplied twice") {
		t.Fatalf("module and legacy entry = %v", err)
	}
	two, _ := module.NewSet(&capModule{name: "b"})
	_ = two.Supply(module.Legacy{Module: "b", Value: module.Handlers{}}, module.Legacy{Module: "b", Value: module.Handlers{}})
	if _, err := two.EventHandlers(); err == nil {
		t.Error("two legacy entries of one capability accepted")
	}
	// A legacy value that is no such capability is not collected for it, and CheckSupplied names
	// it once the collectors ran: it would be dropped without a word otherwise.
	other, _ := module.NewSet(&capModule{name: "b"})
	_ = other.Supply(module.Legacy{Module: "b", Value: "not a capability"}, module.Legacy{Module: "b", Value: module.Handlers{}})
	if ps, err := module.Capabilities[module.EventHandlerProvider](other); err != nil || len(ps) != 1 {
		t.Fatalf("capabilities = %v, %v", ps, err)
	}
	if err := other.CheckSupplied(); err == nil || !strings.Contains(err.Error(), "legacy entry string") ||
		strings.Contains(err.Error(), "module.Handlers") {
		t.Fatalf("CheckSupplied = %v, want only the string entry", err)
	}
	read, _ := module.NewSet(&capModule{name: "b"})
	_ = read.Supply(module.Legacy{Module: "b", Value: module.Handlers{}})
	if err := read.CheckSupplied(); err == nil {
		t.Error("an entry no collector read yet passed CheckSupplied")
	}
	if _, err := read.EventHandlers(); err != nil {
		t.Fatal(err)
	}
	if err := read.CheckSupplied(); err != nil {
		t.Errorf("CheckSupplied after the collector = %v", err)
	}
}

// routeModule implements PublicRouter and APIRouter with the patterns it is given.
type routeModule struct {
	capModule
	public, api []string
}

func (m *routeModule) PublicRoutes(mux *http.ServeMux) {
	for _, p := range m.public {
		mux.Handle(p, http.NotFoundHandler())
	}
}

func (m *routeModule) APIRoutes(mux *http.ServeMux, chain httpx.Chain) {
	for _, p := range m.api {
		mux.Handle(p, chain.Then(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(m.name)) })))
	}
}

func TestMountPublicAndAPI(t *testing.T) {
	s, _ := module.NewSet(
		&routeModule{capModule: capModule{name: "a"}, public: []string{"GET /ics/{file}"}, api: []string{"POST /api/a/bulk"}},
		&capModule{name: "b"},
		&routeModule{capModule: capModule{name: "c"}, public: []string{"GET /share/{token}"}},
	)
	mux := http.NewServeMux()
	if err := s.MountPublic(mux); err != nil {
		t.Fatal(err)
	}
	var calls int
	count := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; next.ServeHTTP(w, r) })
	}
	if err := s.MountAPI(mux, httpx.Chain{count}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/ics/x.ics", "/share/t"} {
		if _, pattern := mux.Handler(httptest.NewRequest("GET", p, nil)); pattern == "" {
			t.Errorf("%s not mounted", p)
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/a/bulk", nil))
	if rec.Body.String() != "a" || calls != 1 {
		t.Fatalf("api route: %q, chain ran %d times", rec.Body, calls)
	}

	clash, _ := module.NewSet(
		&routeModule{capModule: capModule{name: "a"}, public: []string{"GET /share/{token}"}},
		&routeModule{capModule: capModule{name: "c"}, public: []string{"GET /share/{token}"}, api: []string{"POST /api/c/x", "POST /api/c/x"}},
	)
	if err := clash.MountPublic(http.NewServeMux()); err == nil || !strings.Contains(err.Error(), "module c: public routes") {
		t.Fatalf("conflicting public routes = %v", err)
	}
	if err := clash.MountAPI(http.NewServeMux(), nil); err == nil || !strings.Contains(err.Error(), "module c: api routes") {
		t.Fatalf("conflicting api routes = %v", err)
	}
}

// uploadModule implements MultipartRoutes.
type uploadModule struct {
	capModule
	prefixes []string
}

func (m *uploadModule) MultipartPrefixes() []string { return m.prefixes }

func TestMultipartPrefixes(t *testing.T) {
	s, _ := module.NewSet(
		&uploadModule{capModule: capModule{name: "documents"}, prefixes: []string{"/api/documents"}},
		&capModule{name: "utilities"},
		&uploadModule{capModule: capModule{name: "invest"}, prefixes: []string{"/api/invest/imports", "/api/invest/upcoming-vests"}},
	)
	_ = s.Supply(module.Legacy{Module: "utilities", Value: module.Prefixes{"/api/utilities/scan"}})
	got, err := s.MultipartPrefixes()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/api/documents", "/api/utilities/scan", "/api/invest/imports", "/api/invest/upcoming-vests"}; !slices.Equal(got, want) {
		t.Fatalf("prefixes = %v", got)
	}
	for _, tc := range []struct {
		name string
		mods []module.Module
		want string
	}{
		{"foreign tree", []module.Module{&uploadModule{capModule: capModule{name: "mail"}, prefixes: []string{"/api/documents"}}}, "outside /api/mail"},
		{"name prefix only", []module.Module{&uploadModule{capModule: capModule{name: "doc"}, prefixes: []string{"/api/documents"}}}, "outside /api/doc"},
		{"duplicate", []module.Module{&uploadModule{capModule: capModule{name: "a"}, prefixes: []string{"/api/a/x", "/api/a/x"}}}, "twice"},
	} {
		bad, _ := module.NewSet(tc.mods...)
		if _, err := bad.MultipartPrefixes(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

// historyModule implements HistoryKindsProvider.
type historyModule struct {
	capModule
	kinds map[string]history.Kind
}

func (m *historyModule) RPCHistoryKinds() map[string]history.Kind { return m.kinds }

func TestHistoryKinds(t *testing.T) {
	s, _ := module.NewSet(
		&historyModule{capModule{name: "finance"}, map[string]history.Kind{"/lifeholder.finance.v1.ImportService/CommitImport": history.Import}},
		&capModule{name: "mail"},
		&historyModule{capModule{name: "invest"}, map[string]history.Kind{"/lifeholder.invest.v1.InvestService/CommitImport": history.Import}},
	)
	got, err := s.HistoryKinds()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["/lifeholder.invest.v1.InvestService/CommitImport"] != history.Import {
		t.Fatalf("kinds = %v", got)
	}
	foreign, _ := module.NewSet(&historyModule{capModule{name: "mail"}, map[string]history.Kind{"/lifeholder.finance.v1.ImportService/CommitImport": history.Import}})
	if _, err := foreign.HistoryKinds(); err == nil || !strings.Contains(err.Error(), "outside /lifeholder.mail.") {
		t.Fatalf("foreign procedure = %v", err)
	}
	// A module whose name starts another's (fin, finance) is no owner of its procedures.
	prefix, _ := module.NewSet(&historyModule{capModule{name: "fin"}, map[string]history.Kind{"/lifeholder.finance.v1.ImportService/CommitImport": history.Import}})
	if _, err := prefix.HistoryKinds(); err == nil {
		t.Fatal("procedure of a module whose name is longer accepted")
	}
}

// sourceModule implements HealthSourcesProvider.
type sourceModule struct {
	capModule
	sources []module.HealthSource
}

func (m *sourceModule) HealthSources() []module.HealthSource { return m.sources }

func TestHealthSources(t *testing.T) {
	s, _ := module.NewSet(
		&sourceModule{capModule{name: "mail"}, []module.HealthSource{{Key: "gmail", Kinds: []string{"mail.sync_account"}, Integration: true}}},
		&capModule{name: "search"},
		&sourceModule{capModule{name: "syshealth"}, []module.HealthSource{{Key: "llm"}, {Key: "jobs"}}},
	)
	_ = s.Supply(module.Legacy{Module: "search", Value: module.HealthSources{{Key: "embeddings", Kinds: []string{"search.embed"}}}})
	got, err := s.HealthSources()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, src := range got {
		keys = append(keys, src.Key)
	}
	if !slices.Equal(keys, []string{"gmail", "embeddings", "llm", "jobs"}) {
		t.Fatalf("sources = %v", keys)
	}
	for _, tc := range []struct {
		name string
		mods []module.Module
		want string
	}{
		{"key", []module.Module{&sourceModule{capModule{name: "a"}, []module.HealthSource{{Key: "x"}}},
			&sourceModule{capModule{name: "b"}, []module.HealthSource{{Key: "x"}}}}, "health source"},
		{"kind", []module.Module{&sourceModule{capModule{name: "a"}, []module.HealthSource{{Key: "x", Kinds: []string{"a.sync"}},
			{Key: "y", Kinds: []string{"a.sync"}}}}}, "job kind of a health source"},
	} {
		bad, _ := module.NewSet(tc.mods...)
		if _, err := bad.HealthSources(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}
