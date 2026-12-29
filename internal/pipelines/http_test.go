package pipelines

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	rule    Rule
	err     error
	draft   Draft
	enabled bool
	patch   Patch
	limit   int
	ruleID  *uuid.UUID
	ls      ListScope
}

func (f *fakeUseCases) List(_ context.Context, _ scope.Scope, ls ListScope) ([]Rule, error) {
	f.ls = ls
	return []Rule{f.rule}, f.err
}
func (f *fakeUseCases) Get(context.Context, scope.Scope, uuid.UUID) (Rule, error) {
	return f.rule, f.err
}
func (f *fakeUseCases) Create(_ context.Context, _ scope.Scope, d Draft, enabled bool) (Rule, error) {
	f.draft, f.enabled = d, enabled
	return f.rule, f.err
}
func (f *fakeUseCases) Update(_ context.Context, _ scope.Scope, _ uuid.UUID, p Patch) (Rule, error) {
	f.patch = p
	return f.rule, f.err
}
func (f *fakeUseCases) Delete(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeUseCases) DryRun(_ context.Context, _ scope.Scope, _ uuid.UUID, n int) (DryRunResult, error) {
	f.limit = n
	return DryRunResult{Evaluated: 3, Matched: 1, Samples: []DryRunSample{{EventID: uuid.New(), EventKind: "document.created",
		SubjectKind: "document", SubjectID: uuid.New(), Steps: []Rendered{{Action: "task.create", Params: json.RawMessage(`{"title":"x"}`)}}}}}, f.err
}
func (f *fakeUseCases) DryRunDraft(_ context.Context, _ scope.Scope, d Draft, n int) (DryRunResult, error) {
	f.draft, f.limit = d, n
	return DryRunResult{}, f.err
}
func (f *fakeUseCases) Runs(_ context.Context, _ scope.Scope, rule *uuid.UUID, limit int) ([]Run, error) {
	f.ruleID, f.limit = rule, limit
	return []Run{{ID: uuid.New(), OwnerID: me.UserID, RuleName: "r", Status: RunMatched,
		Steps: []RunStep{{Action: "task.create", ProposalID: uuid.New(), Status: "executed"}}}}, f.err
}
func (f *fakeUseCases) Catalog() (Catalog, error) {
	return Catalog{Triggers: []TriggerInfo{{Kind: "document.created", SubjectKind: "document",
		Fields: []FieldInfo{{Name: "event.kind", Type: FieldString}}}},
		Actions:   []ActionInfo{{Kind: "task.create", ParamsSchema: json.RawMessage(`{"type":"object"}`), AutoApprove: true}},
		Functions: []string{"day(time) string"}}, f.err
}

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func newHTTP(uc UseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s), httpx.CSRF(origin)}, NewServer(uc), discard)
	return mux
}

func do(t *testing.T, h http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sampleRule() Rule {
	return Rule{ID: uuid.New(), OwnerID: me.UserID, HouseholdID: me.HouseholdID, Visibility: scope.Private, Name: "r",
		TriggerKind: "document.created", Steps: []Step{{Action: "task.create", Params: map[string]any{"title": "x"}}},
		Origin: OriginUser}
}

func TestHTTPRoutes(t *testing.T) {
	uc := &fakeUseCases{rule: sampleRule()}
	h := newHTTP(uc, me)
	id := uc.rule.ID.String()
	tests := []struct {
		method, path, body string
		want               int
		check              func(t *testing.T, body string)
	}{
		{"GET", "/api/pipelines/rules?scope=household", "", 200, func(t *testing.T, body string) {
			if uc.ls != ListHousehold || !strings.Contains(body, `"is_mine":true`) {
				t.Errorf("list: %s %s", uc.ls, body)
			}
		}},
		{"POST", "/api/pipelines/rules", `{"name":"n","trigger_kind":"document.created","condition":"true",
			"steps":[{"action":"task.create","params":{"title":"x"},"auto":true}],"visibility":"household","enabled":true}`, 201,
			func(t *testing.T, _ string) {
				d := uc.draft
				if d.Name != "n" || d.Condition != "true" || d.Visibility != scope.Household || !d.Steps[0].Auto || !uc.enabled {
					t.Errorf("draft = %+v enabled=%v", d, uc.enabled)
				}
			}},
		{"GET", "/api/pipelines/rules/" + id, "", 200, nil},
		{"PATCH", "/api/pipelines/rules/" + id, `{"enabled":false,"steps":[]}`, 200, func(t *testing.T, _ string) {
			if uc.patch.Enabled == nil || *uc.patch.Enabled || uc.patch.Steps == nil || uc.patch.Name != nil {
				t.Errorf("patch = %+v", uc.patch)
			}
		}},
		{"DELETE", "/api/pipelines/rules/" + id, "", 204, nil},
		{"POST", "/api/pipelines/rules/" + id + "/dry-run", `{"limit":50}`, 200, func(t *testing.T, body string) {
			if uc.limit != 50 || !strings.Contains(body, `"matched":1`) || !strings.Contains(body, `"params":{"title":"x"}`) {
				t.Errorf("dry run: %d %s", uc.limit, body)
			}
		}},
		{"POST", "/api/pipelines/rules/" + id + "/dry-run", "", 200, nil},
		{"POST", "/api/pipelines/dry-run", `{"rule":{"name":"d","trigger_kind":"document.created","steps":[]}}`, 200, func(t *testing.T, _ string) {
			if uc.draft.Name != "d" || uc.limit != 0 {
				t.Errorf("draft dry run %+v", uc.draft)
			}
		}},
		{"GET", "/api/pipelines/runs?rule_id=" + id + "&limit=5", "", 200, func(t *testing.T, body string) {
			if uc.ruleID == nil || *uc.ruleID != uc.rule.ID || uc.limit != 5 || !strings.Contains(body, `"status":"executed"`) {
				t.Errorf("runs: %s", body)
			}
		}},
		{"GET", "/api/pipelines/catalog", "", 200, func(t *testing.T, body string) {
			if !strings.Contains(body, `"params_schema":{"type":"object"}`) || !strings.Contains(body, `"auto_approve":true`) {
				t.Errorf("catalog: %s", body)
			}
		}},
		{"GET", "/api/pipelines/runs?limit=0", "", 400, nil},
	}
	for _, tc := range tests {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			rec := do(t, h, tc.method, tc.path, tc.body)
			if rec.Code != tc.want {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if tc.check != nil {
				tc.check(t, rec.Body.String())
			}
		})
	}
}

func TestHTTPErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
		code string
	}{
		{"validation", &ValidationError{Problems: []Problem{{Field: "condition", Message: "1:7: unknown field nope"}}}, 422, "invalid_rule"},
		{"not found", ErrNotFound, 404, "not_found"},
		{"forbidden", ErrForbidden, 403, "not_owner"},
		{"system", ErrSystem, 409, "system_rule"},
		{"invalid", ErrInvalid, 400, "bad_request"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := &fakeUseCases{rule: sampleRule(), err: tc.err}
			rec := do(t, newHTTP(uc, me), "POST", "/api/pipelines/rules", `{"name":"n","trigger_kind":"x.y","steps":[]}`)
			var p struct {
				Code   string `json:"code"`
				Errors []struct {
					Field, Message string
				} `json:"errors"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || rec.Code != tc.want || p.Code != tc.code {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
			if tc.code == "invalid_rule" && (len(p.Errors) != 1 || p.Errors[0].Field != "condition") {
				t.Errorf("field errors = %+v", p.Errors)
			}
		})
	}
	if rec := do(t, newHTTP(&fakeUseCases{}, scope.Scope{}), "GET", "/api/pipelines/rules", ""); rec.Code != 401 {
		t.Errorf("no scope: %d", rec.Code)
	}
	big := `{"name":"` + strings.Repeat("x", maxBody) + `"}`
	if rec := do(t, newHTTP(&fakeUseCases{}, me), "POST", "/api/pipelines/rules", big); rec.Code != 413 {
		t.Errorf("oversized: %d", rec.Code)
	}
}
