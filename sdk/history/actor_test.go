package history

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestForJob(t *testing.T) {
	prop := uuid.New()
	tests := []struct {
		kind string
		args string
		want Kind
		run  uuid.UUID
	}{
		{"finance.categorize", `{}`, Categorizer, JobRun(1)},
		{"finance.sync_account", `{}`, Import, JobRun(1)},
		{"mail.attachment", `{}`, Import, JobRun(1)},
		{"documents.extract", `{}`, Import, JobRun(1)},
		{"pipelines.run_rule", `{}`, Pipeline, JobRun(1)},
		{"events.dispatch", `{}`, Pipeline, JobRun(1)},
		{"actions.execute", `{"proposal_id":"` + prop.String() + `"}`, Action, prop},
		{"actions.execute", `not json`, Action, JobRun(1)},
		{"actions.revert", `{"proposal_id":"` + prop.String() + `"}`, User, JobRun(1)},
	}
	for _, tc := range tests {
		a := ForJob(tc.kind, 1, []byte(tc.args))
		if a.Kind != tc.want || a.RunID != tc.run || a.Label() != tc.kind {
			t.Errorf("%s: %+v (label %q), want %s run %s", tc.kind, a, a.Label(), tc.want, tc.run)
		}
	}
	if JobRun(1) == JobRun(2) || JobRun(7) != JobRun(7) {
		t.Fatal("job runs are not stable per job id")
	}
}

func TestSettings(t *testing.T) {
	if k, r, l := Settings(context.Background()); k != "" || r != "" || l != "" {
		t.Fatalf("no actor: %q %q %q", k, r, l)
	}
	run := uuid.New()
	k, r, l := Settings(With(context.Background(), New(Agent, run, strings.Repeat("x", 300))))
	if k != "agent" || r != run.String() || len(l) != MaxLabel {
		t.Fatalf("settings = %q %q %d", k, r, len(l))
	}
}

func TestMiddlewareLabelsTheMatchedRoute(t *testing.T) {
	var got Actor
	var label string
	api := http.NewServeMux()
	api.HandleFunc("PATCH /api/finance/transactions/{id}", func(_ http.ResponseWriter, r *http.Request) {
		got, _ = From(r.Context())
		label = got.Label()
	})
	api.HandleFunc("POST /api/finance/imports", func(_ http.ResponseWriter, r *http.Request) {
		got, _ = From(r.Context())
		label = got.Label()
	})
	h := Middleware(api)

	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPatch, "/api/finance/transactions/"+uuid.NewString(), nil))
	if got.Kind != User || got.RunID == uuid.Nil || label != "PATCH /api/finance/transactions/{id}" {
		t.Fatalf("actor = %+v, label %q", got, label)
	}
	first := got.RunID
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/finance/imports", nil))
	if got.Kind != Import || got.RunID == first {
		t.Fatalf("import actor = %+v", got)
	}

	MCP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, _ = From(r.Context()) })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/mcp", nil))
	if got.Kind != MCPClient || got.Label() != "mcp" {
		t.Fatalf("mcp actor = %+v", got)
	}
}

func TestLabelBeforeRouting(t *testing.T) {
	var a Actor
	Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { a, _ = From(r.Context()) })).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/x/secret-name", nil))
	if a.Label() != "DELETE" {
		t.Fatalf("label without a matched route = %q (the path must never be the label)", a.Label())
	}
}
