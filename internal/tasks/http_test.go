package tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	task   Task
	err    error
	in     NewTask
	filter ListFilter
	patch  Patch
	items  []DeadlineItem
	hz     int
	month  time.Time
	act    MonthActivity
	tpls   []TemplateState
	tplKey string
	tplCh  TemplateChange
}

func (f *fakeUseCases) Activity(_ context.Context, _ scope.Scope, m time.Time) (MonthActivity, error) {
	f.month = m
	return f.act, f.err
}
func (f *fakeUseCases) Templates(context.Context, scope.Scope) ([]TemplateState, error) {
	return f.tpls, f.err
}
func (f *fakeUseCases) SetTemplate(_ context.Context, _ scope.Scope, key string, ch TemplateChange) (TemplateState, error) {
	f.tplKey, f.tplCh = key, ch
	if len(f.tpls) == 0 {
		return TemplateState{}, f.err
	}
	return f.tpls[0], f.err
}

func (f *fakeUseCases) Create(_ context.Context, _ scope.Scope, n NewTask) (Task, bool, error) {
	f.in = n
	return f.task, true, f.err
}
func (f *fakeUseCases) List(_ context.Context, _ scope.Scope, fl ListFilter) ([]Task, error) {
	f.filter = fl
	return []Task{f.task}, f.err
}
func (f *fakeUseCases) Get(context.Context, scope.Scope, uuid.UUID) (Task, error) {
	return f.task, f.err
}
func (f *fakeUseCases) Update(_ context.Context, _ scope.Scope, _ uuid.UUID, p Patch) (Task, error) {
	f.patch = p
	return f.task, f.err
}
func (f *fakeUseCases) Delete(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeUseCases) Deadlines(_ context.Context, _ scope.Scope, h int) ([]DeadlineItem, time.Time, error) {
	f.hz = h
	return f.items, *day("2026-11-20"), f.err
}

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func newHTTP(uc UseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
	Mount(mux, httpx.Chain{withScope, httpx.CSRF(origin)}, NewServer(uc), discard)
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

func TestHTTPRoutes(t *testing.T) {
	src := uuid.New()
	uc := &fakeUseCases{task: Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Household, Title: "Müll",
		Status: StatusOpen, Due: day("2026-12-01"), SourceKind: "shipment", SourceID: src, Origin: OriginAction}}
	h := newHTTP(uc, me)
	id := uc.task.ID.String()
	tests := []struct {
		method, path, body string
		want               int
		check              func(t *testing.T, body string)
	}{
		{"GET", "/api/tasks", "", 200, func(t *testing.T, body string) {
			if !uc.filter.Open || !strings.Contains(body, `"due":"2026-12-01"`) || !strings.Contains(body, `"subject_kind":"shipment"`) ||
				!strings.Contains(body, `"is_mine":true`) {
				t.Errorf("list %+v: %s", uc.filter, body)
			}
		}},
		{"GET", "/api/tasks?state=closed&scope=mine&limit=5", "", 200, func(t *testing.T, _ string) {
			if uc.filter.Open || uc.filter.Scope != ListMine || uc.filter.Limit != 5 {
				t.Errorf("filter = %+v", uc.filter)
			}
		}},
		{"POST", "/api/tasks", `{"title":"Müll","due":"2026-12-01","visibility":"household"}`, 201, func(t *testing.T, _ string) {
			if uc.in.Title != "Müll" || uc.in.Origin != OriginUser || uc.in.Visibility != scope.Household || uc.in.Due == nil {
				t.Errorf("in = %+v", uc.in)
			}
		}},
		{"GET", "/api/tasks/" + id, "", 200, nil},
		{"PATCH", "/api/tasks/" + id, `{"status":"done","clear_due":true}`, 200, func(t *testing.T, _ string) {
			if uc.patch.Status == nil || *uc.patch.Status != StatusDone || !uc.patch.ClearDue {
				t.Errorf("patch = %+v", uc.patch)
			}
		}},
		{"DELETE", "/api/tasks/" + id, "", 204, nil},
		{"GET", "/api/tasks?state=later", "", 400, nil},
		{"POST", "/api/tasks", `{"title":"x","due":"soon"}`, 400, nil},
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
	for err, want := range map[error]int{ErrNotFound: 404, ErrForbidden: 403, ErrInvalid: 400} {
		rec := do(t, newHTTP(&fakeUseCases{err: err}, me), "DELETE", "/api/tasks/"+uuid.NewString(), "")
		var p struct{ Code string }
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		if rec.Code != want || p.Code == "" {
			t.Errorf("%v: %d %s", err, rec.Code, rec.Body)
		}
	}
	if rec := do(t, newHTTP(&fakeUseCases{}, scope.Scope{}), "GET", "/api/tasks", ""); rec.Code != 401 {
		t.Errorf("no scope: %d", rec.Code)
	}
}

func TestModule(t *testing.T) {
	m, err := New(Deps{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := set.EventCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{KindCreated, KindUpdated, KindCompleted, KindDeleted} {
		if _, ok := cat.Lookup(k); !ok {
			t.Errorf("%s not declared", k)
		}
	}
	if reg, err := set.ActionRegistry(); err != nil || !slices.Equal(reg.Kinds(), []string{ActionCreate, ActionUpdate}) {
		t.Errorf("actions = %v %v", reg, err)
	}
	// The tools are generated (lhtools) over the Agent server; the module serves their methods
	// there and the web app's TaskService on the public server.
	if tools, err := set.ToolRegistry(); err != nil || len(tools.Names()) != 0 {
		t.Errorf("hand-written tools: %v %v", tools, err)
	}
	srvs, err := rpc.New(rpc.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterRPC(srvs); err != nil {
		t.Fatal(err)
	}
	var public, agent []string
	for spec := range srvs.Public.Specs() {
		public = append(public, spec.Procedure)
	}
	for spec := range srvs.Agent.Specs() {
		agent = append(agent, spec.Procedure)
	}
	if len(public) != 9 || !slices.Contains(public, tasksv1connect.TaskServiceUpdateTaskProcedure) {
		t.Errorf("public procedures = %v", public)
	}
	if !slices.Equal(agent, []string{tasksv1connect.TasksAgentServiceListTasksProcedure, tasksv1connect.TasksAgentServicePlanTaskUpdateProcedure}) {
		t.Errorf("agent procedures = %v", agent)
	}
}

func TestListForAgent(t *testing.T) {
	src := uuid.New()
	uc := &fakeUseCases{task: Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Title: "x", Status: StatusOpen,
		Due: day("2026-12-01"), SourceKind: "shipment", SourceID: src}}
	out, err := listForAgent(context.Background(), uc, me, false, 500)
	if err != nil || len(out.Tasks) != 1 || uc.filter.Limit != 50 || !uc.filter.Open {
		t.Fatalf("%+v %+v %v", out, uc.filter, err)
	}
	got := out.Tasks[0]
	if got.GetDue() != "2026-12-01" || got.GetSource() != "shipment:"+src.String() || !got.GetMine() || got.GetShared() {
		t.Errorf("tool task = %+v", got)
	}
}
