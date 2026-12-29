package search

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestModuleWiring(t *testing.T) {
	for _, withEmbedder := range []bool{false, true} {
		f := newFixture(t, false)
		d := Deps{DB: f.db, Jobs: f.jobs, Chunkers: chunkerMap{"note": f.notes}, Refs: f.refs, Logger: discard}
		if withEmbedder {
			d.Embedder = embed.NewFake(1024)
		}
		m, err := New(d)
		if err != nil {
			t.Fatal(err)
		}
		set, err := module.NewSet(m)
		if err != nil {
			t.Fatal(err)
		}
		c := jobs.NewCollector()
		if err := set.RegisterJobs(c); err != nil {
			t.Fatal(err)
		}
		if got := len(c.Periodic()); got != map[bool]int{false: 0, true: 1}[withEmbedder] {
			t.Fatalf("embedder %v: %d periodic jobs", withEmbedder, got)
		}
		if m.Index() == nil || m.EventHandler() == nil || m.Service() == nil {
			t.Fatal("accessors")
		}
		tools := m.Tools()
		if len(tools) != 1 || tools[0].Name() != ToolName || tools[0].Mutating() {
			t.Fatalf("tools %v", tools)
		}
		mux := http.NewServeMux()
		m.Routes(mux, httpx.Chain{withScope(f.hh.A)})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/search?q=nothing", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("search served %d: %s", rec.Code, rec.Body)
		}
	}
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	f := newFixture(t, false)
	if _, err := New(Deps{DB: f.db, Jobs: f.jobs, Chunkers: chunkerMap{}, Refs: f.refs, Logger: discard,
		Embedder: embed.NewFake(768)}); err == nil {
		t.Fatal("a 768-dimensional embedder was accepted")
	}
}

func TestToolSearchesInScope(t *testing.T) {
	f := newFixture(t, false)
	a := f.hh.A
	id := f.note(t, a, scope.Household, "de", "Garantie Staubsauger bis 2027")
	tool, err := NewTool(f.svc, MailKinds{})
	if err != nil {
		t.Fatal(err)
	}
	if tool.Name() != ToolName {
		t.Fatal(tool.Name())
	}
	out, err := searchTool(f.svc, MailKinds{})(context.Background(), f.hh.B, ToolInput{Query: "Staubsauger", Scope: "bogus"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Results) != 1 || out.Results[0].Ref != "note:"+id.String() || !out.Results[0].Shared || out.Results[0].Mine ||
		out.Results[0].Excerpt == "" || out.Note == "" {
		t.Fatalf("out %+v", out)
	}
}
