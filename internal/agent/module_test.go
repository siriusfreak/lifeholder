package agent

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

func TestModuleWiring(t *testing.T) {
	f := newFixture(t, say("x"))
	tools, _ := agenttools.NewRegistry()
	base := ServiceDeps{DB: f.db, Models: f.model, Tools: tools, Refs: f.refs, Proposals: f.proposals,
		Publisher: f.svc.publisher, Logger: discard}
	if _, err := New(Config{}, ServiceDeps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Config{}, base)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Actions()) != 0 || len(m.svc.own) != 0 || m.Service().ModelID() != DefaultModel {
		t.Fatal("no web search: no own tools or actions")
	}
	withWeb := base
	withWeb.WebSearch = f.web
	m, err = New(Config{ModelID: "m"}, withWeb)
	if err != nil {
		t.Fatal(err)
	}
	if a := m.Actions(); len(a) != 1 || a[0].Kind() != ActionWebSearch {
		t.Fatalf("actions %v", a)
	}
	if len(m.svc.own) != 1 || m.svc.own[0].Name() != WebSearchTool {
		t.Fatalf("own tools %v", m.svc.own)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if _, err := set.ActionRegistry(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{withScope(f.hh.A)})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/agent/sessions", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("sessions %d: %s", rec.Code, rec.Body)
	}
}
