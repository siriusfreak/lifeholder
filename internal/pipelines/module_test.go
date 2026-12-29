package pipelines

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

func TestModuleWiring(t *testing.T) {
	m, err := New(Deps{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := set.EventCatalog(testSpecs[:4]...)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{KindRuleChanged, KindRunRecorded} {
		if _, ok := cat.Lookup(k); !ok {
			t.Errorf("kind %s not declared", k)
		}
	}
	reg, err := set.ActionRegistry(fakeAction{kind: "task.create", auto: true, internal: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Get(ActionCreateRule); !ok {
		t.Error("pipeline.create_rule not registered")
	}
	tools, err := set.ToolRegistry() // refuses mutating tools that are not proposing tools
	if err != nil {
		t.Fatal(err)
	}
	if names := tools.Names(); len(names) != 1 || names[0] != "propose_rule" || !m.Tools()[0].Mutating() {
		t.Errorf("tools = %v", names)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if err := m.Bind(cat, reg); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	var _ events.Handler = m.Handler()
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/pipelines/catalog", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("catalog without scope: %d", rec.Code)
	}
}
