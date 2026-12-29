package module_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

type fakeModule struct {
	module.Base
	name     string
	kinds    []events.KindSpec
	chunkers []index.Chunker
	resolver []refs.Resolver
	jobsErr  error
	startErr error
	started  *[]string
}

func (m *fakeModule) Name() string { return m.name }
func (m *fakeModule) Routes(mux *http.ServeMux, mw httpx.Chain) {
	mux.Handle("GET /api/"+m.name+"/ping", mw.ThenFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(m.name))
	}))
}
func (m *fakeModule) EventKinds() []events.KindSpec { return m.kinds }
func (m *fakeModule) Chunkers() []index.Chunker     { return m.chunkers }
func (m *fakeModule) Resolvers() []refs.Resolver    { return m.resolver }
func (m *fakeModule) Jobs(jobs.Registry) error      { return m.jobsErr }
func (m *fakeModule) Start(ctx context.Context) error {
	if m.started != nil {
		*m.started = append(*m.started, m.name)
	}
	return m.startErr
}

type kindOnly string

func (k kindOnly) SubjectKind() string { return string(k) }
func (kindOnly) Chunks(context.Context, pgx.Tx, uuid.UUID) ([]index.Chunk, error) {
	return nil, nil
}
func (kindOnly) Resolve(context.Context, pgx.Tx, []uuid.UUID) ([]refs.Ref, error) { return nil, nil }

func TestNewSetValidatesNames(t *testing.T) {
	tests := []struct {
		name  string
		mods  []module.Module
		valid bool
	}{
		{"ok", []module.Module{&fakeModule{name: "documents"}, &fakeModule{name: "mail"}}, true},
		{"duplicate", []module.Module{&fakeModule{name: "mail"}, &fakeModule{name: "mail"}}, false},
		{"bad name", []module.Module{&fakeModule{name: "Mail-2"}}, false},
		{"nil", []module.Module{nil}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := module.NewSet(tc.mods...)
			if (err == nil) != tc.valid {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestEventCatalogNamespaces(t *testing.T) {
	ok, _ := module.NewSet(
		&fakeModule{name: "documents", kinds: []events.KindSpec{{Kind: "document.created", SubjectKind: "document"}}},
		&fakeModule{name: "shipments", kinds: []events.KindSpec{{Kind: "shipments.synced", SubjectKind: "shipment"}}},
	)
	cat, err := ok.EventCatalog(events.KindSpec{Kind: "platform.ping", SubjectKind: "x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"document.created", "shipments.synced", "platform.ping"} {
		if _, found := cat.Lookup(k); !found {
			t.Errorf("%s missing", k)
		}
	}
	bad, _ := module.NewSet(&fakeModule{name: "mail", kinds: []events.KindSpec{{Kind: "document.created", SubjectKind: "document"}}})
	if _, err := bad.EventCatalog(); err == nil || !strings.Contains(err.Error(), "outside its namespace") {
		t.Fatalf("foreign kind accepted: %v", err)
	}
}

func TestRegistriesRejectDuplicates(t *testing.T) {
	s, _ := module.NewSet(
		&fakeModule{name: "a", chunkers: []index.Chunker{kindOnly("doc")}, resolver: []refs.Resolver{kindOnly("doc")}},
		&fakeModule{name: "b", chunkers: []index.Chunker{kindOnly("doc")}, resolver: []refs.Resolver{kindOnly("doc")}},
	)
	if _, err := s.Chunkers(); err == nil {
		t.Error("duplicate chunker accepted")
	}
	if _, err := s.RefRegistry(); err == nil {
		t.Error("duplicate resolver accepted")
	}
	one, _ := module.NewSet(&fakeModule{name: "a", chunkers: []index.Chunker{kindOnly("doc")}})
	if c, err := one.Chunkers(); err != nil || c["doc"] == nil {
		t.Errorf("chunkers = %v, %v", c, err)
	}
	if _, err := one.ActionRegistry(); err != nil {
		t.Error(err)
	}
	if _, err := one.ToolRegistry(); err != nil {
		t.Error(err)
	}
}

func TestJobsStartAndMount(t *testing.T) {
	var started []string
	boom := errors.New("boom")
	s, _ := module.NewSet(&fakeModule{name: "a", started: &started}, &fakeModule{name: "b", started: &started, startErr: boom}, &fakeModule{name: "c", started: &started})
	if err := s.Start(context.Background()); !errors.Is(err, boom) || !slices.Equal(started, []string{"a", "b"}) {
		t.Fatalf("start: %v %v", err, started)
	}
	if err := s.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Fatal(err)
	}
	bad, _ := module.NewSet(&fakeModule{name: "x", jobsErr: boom})
	if err := bad.RegisterJobs(jobs.NewCollector()); !errors.Is(err, boom) {
		t.Fatalf("jobs err = %v", err)
	}

	mux := http.NewServeMux()
	var calls int
	count := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; next.ServeHTTP(w, r) })
	}
	s.Mount(mux, httpx.Chain{count})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/b/ping", nil))
	if rec.Body.String() != "b" || calls != 1 {
		t.Fatalf("mounted route: %q calls=%d", rec.Body, calls)
	}
	// Unknown API paths also go through the chain first (an outsider gets 401, not a map of the
	// API), then a JSON 404.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/b/nope", nil))
	if rec.Code != http.StatusNotFound || calls != 2 || !strings.Contains(rec.Header().Get("Content-Type"), "json") {
		t.Fatalf("unknown api path: %d %q calls=%d", rec.Code, rec.Header().Get("Content-Type"), calls)
	}
	deny := func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	}
	guarded := http.NewServeMux()
	s.Mount(guarded, httpx.Chain{deny})
	rec = httptest.NewRecorder()
	guarded.ServeHTTP(rec, httptest.NewRequest("GET", "/api/b/ping", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("route served past a denying chain: %d", rec.Code)
	}
	if got := s.Names(); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("names = %v", got)
	}
}

func TestBaseDefaults(t *testing.T) {
	var b module.Base
	if b.Jobs(nil) != nil || b.EventKinds() != nil || b.Actions() != nil || b.Tools() != nil || b.Chunkers() != nil ||
		b.Resolvers() != nil || b.Start(context.Background()) != nil {
		t.Fatal("Base must be empty")
	}
}

type rpcModule struct {
	module.Base
	name string
}

func (m *rpcModule) Name() string                       { return m.name }
func (m *rpcModule) Routes(*http.ServeMux, httpx.Chain) {}
func (m *rpcModule) RPC(s *rpc.Servers) {
	s.Public.Register(connect.Method{Spec: connect.Spec{Procedure: "/lifeholder.dup.v1.DupService/Get"},
		Handler: func(context.Context, connect.Spec, connect.ServerStream) error { return nil }})
}

func TestRegisterRPC(t *testing.T) {
	servers, err := rpc.New(rpc.Config{})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(&rpcModule{name: "first"}, &fakeModule{name: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterRPC(servers); err != nil {
		t.Fatal(err)
	}
	var procs []string
	for spec := range servers.Public.Specs() {
		procs = append(procs, spec.Procedure)
	}
	if !slices.Equal(procs, []string{"/lifeholder.dup.v1.DupService/Get"}) {
		t.Fatalf("procedures = %v", procs)
	}
	// A second module registering the same procedure is a wiring error, not a panic.
	dup, _ := module.NewSet(&rpcModule{name: "second"})
	if err := dup.RegisterRPC(servers); err == nil || !strings.Contains(err.Error(), "module second: rpc:") {
		t.Fatalf("duplicate = %v", err)
	}
}
