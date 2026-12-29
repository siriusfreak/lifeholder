package tasks

import (
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/tasks and lifeholder.tasks.v1.TaskService (ARCH-V2 R0.6): the same
// fixtures through both, the same use-case inputs, the same answers in the REST API's shape, the
// same error codes. It holds while both serve the web app.

var partner = uuid.New()

// contractApp mounts both APIs on one mux behind the same chain, as server does.
func contractApp(t *testing.T, uc UseCases) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), me)))
		})
	}
	chain := httpx.Chain{withScope, httpx.CSRF(rpctest.Origin)}
	Mount(mux, chain, NewServer(uc), discard)
	srvs, err := rpc.New(rpc.Config{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	tasksv1connect.RegisterTaskServiceHandler(srvs.Public, NewRPCServer(uc))
	if err := srvs.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	return mux
}

func contractTasks() []Task {
	at := time.Date(2026, 11, 20, 9, 30, 15, 123456789, time.FixedZone("CET", 3600))
	later := at.Add(26 * time.Hour)
	return []Task{
		{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Household, Title: "Rauchmelder prüfen", Notes: "Batterie",
			Due: day("2026-12-01"), Status: StatusDone, CompletedAt: &later, SourceKind: "document", SourceID: uuid.New(),
			Origin: OriginAction, SnoozedUntil: day("2026-11-25"), Priority: PriorityHigh, EscalatedAt: &at,
			Recurrence: RecurCustom, RecurEvery: 2, RecurUnit: UnitWeek, RecurFrom: FromCompletion, AssigneeID: partner,
			Rotation: RotationRoundRobin, CompletedBy: me.UserID, CreatedAt: at, UpdatedAt: later},
		{ID: uuid.New(), OwnerID: partner, Visibility: scope.Private, Title: "Steuer", Status: StatusOpen, Origin: OriginModule,
			Priority: PriorityNormal, SourceKind: "tax_year", SourceID: uuid.New(), Recurrence: RecurYearly, AssigneeID: me.UserID,
			CreatedAt: at, UpdatedAt: at},
		{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Title: "x", Status: StatusDismissed, Origin: OriginUser,
			Priority: PriorityNormal, CompletedBy: partner, CreatedAt: at, UpdatedAt: at},
	}
}

// rpcOnly are the member-id fields of ADR 0008 §4: the RPC carries them, /api/tasks (api/tasks.yaml)
// stays the two-member API it was until it goes. The comparison leaves them out;
// TestRPCMemberIDs checks them.
var rpcOnly = []string{"assignee_member_id", "rotation_member_ids", "member_id", "by_member_id", "enabled_by_member_id"}

// withoutRPCOnly is v without the rpcOnly keys, at any depth.
func withoutRPCOnly(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			if !slices.Contains(rpcOnly, k) {
				out[k] = withoutRPCOnly(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = withoutRPCOnly(val)
		}
		return out
	}
	return v
}

// same checks that REST answered 2xx and RPC 200, and that the answers agree.
func same(t *testing.T, what string, restCode int, restBody []byte, rpcCode int, reason string, msg proto.Message) {
	t.Helper()
	if restCode/100 != 2 || rpcCode != http.StatusOK {
		t.Fatalf("%s: REST %d %s, RPC %d %s", what, restCode, restBody, rpcCode, reason)
	}
	if len(restBody) == 0 {
		return
	}
	rpctest.Equal(t, what, rpctest.REST(t, restBody), withoutRPCOnly(rpctest.RESTShape(t, msg)))
}

func TestContractReads(t *testing.T) {
	for i, task := range contractTasks() {
		uc := &fakeUseCases{task: task}
		h := contractApp(t, uc)
		name := fmt.Sprintf("task %d", i)

		code, body := rpctest.Do(t, h, "GET", "/api/tasks?scope=household&state=closed&limit=7", "")
		restFilter := uc.filter
		var list tasksv1.ListTasksResponse
		rc, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceListTasksProcedure, &tasksv1.ListTasksRequest{
			Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, State: tasksv1.TaskState_TASK_STATE_CLOSED, PageSize: 7}, &list)
		same(t, name+" ListTasks", code, body, rc, reason, &list)
		if restFilter != uc.filter {
			t.Errorf("%s ListTasks filter: REST %+v, RPC %+v", name, restFilter, uc.filter)
		}
		// Defaults: all, open, 50 (the use case's default for 0).
		rpctest.Do(t, h, "GET", "/api/tasks", "")
		restFilter = uc.filter
		rpctest.Call(t, h, tasksv1connect.TaskServiceListTasksProcedure, &tasksv1.ListTasksRequest{}, &list)
		if restFilter != uc.filter {
			t.Errorf("%s ListTasks default filter: REST %+v, RPC %+v", name, restFilter, uc.filter)
		}

		code, body = rpctest.Do(t, h, "GET", "/api/tasks/"+task.ID.String(), "")
		var got tasksv1.GetTaskResponse
		rc, reason = rpctest.Call(t, h, tasksv1connect.TaskServiceGetTaskProcedure, &tasksv1.GetTaskRequest{Id: task.ID.String()}, &got)
		same(t, name+" GetTask", code, body, rc, reason, got.GetTask())
	}
}

func TestContractDeadlinesActivityTemplates(t *testing.T) {
	ts := contractTasks()
	at := ts[0].CreatedAt
	uc := &fakeUseCases{
		items: []DeadlineItem{
			{Key: "task:" + ts[0].ID.String(), Category: CatDocument, Kind: "task", Label: ts[0].Title, Due: ts[0].Due, Task: &ts[0]},
			{Key: "sub", Category: CatSubscription, Kind: "cancel_by", Label: "Netflix", Due: day("2027-01-15"),
				Upcoming: &Upcoming{Category: CatSubscription, Kind: "cancel_by", Due: *day("2027-01-15"), SourceKind: "subscription",
					SourceID: uuid.New(), OwnerID: partner, Visibility: scope.Private}},
			{Key: "tax", Category: CatTax, Kind: "filing", Due: day("2027-07-31"), Year: 2026,
				Upcoming: &Upcoming{Category: CatTax, Kind: "filing", Due: *day("2027-07-31"), Visibility: scope.Household}},
		},
		act: MonthActivity{Month: *day("2026-10-01"),
			Members: []MemberActivity{{UserID: me.UserID, Name: "Ich", Done: 3, Assigned: 4}, {UserID: partner, Name: "Du", Done: 1}},
			Items:   []DoneItem{{TaskID: ts[0].ID, Title: "Müll", CompletedAt: at, By: me.UserID, Recurring: true}, {TaskID: ts[1].ID, Title: "Bad", CompletedAt: at, By: partner}}},
		tpls: []TemplateState{
			{Template: Template{Key: "elster_cert", Shared: false, NeedsCertDate: true, Every: 3, Unit: UnitYear, From: FromDue},
				Enabled: true, EnabledByMe: true, CertExpiresOn: day("2028-03-01"), Next: &ts[1]},
			{Template: Template{Key: "descaling", Shared: true, Every: 1, Unit: UnitMonth, From: FromCompletion}, Enabled: true,
				Rundfunk: &RundfunkFinding{Since: *day("2025-01-01"), Debits: 4, Accounts: 2, Numbers: []string{"123", "456"}, Double: true}},
			{Template: Template{Key: "schufa", Shared: false}},
			{Template: Template{Key: "rundfunk_check", Shared: true, Every: 1, Unit: UnitYear, From: FromDue}, Rundfunk: &RundfunkFinding{Since: *day("2025-01-01")}},
		},
	}
	h := contractApp(t, uc)

	code, body := rpctest.Do(t, h, "GET", "/api/tasks/deadlines?horizon_days=30", "")
	restHz := uc.hz
	var dl tasksv1.ListDeadlinesResponse
	rc, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceListDeadlinesProcedure, &tasksv1.ListDeadlinesRequest{HorizonDays: proto.Int32(30)}, &dl)
	same(t, "ListDeadlines", code, body, rc, reason, &dl)
	if restHz != uc.hz {
		t.Errorf("horizon: REST %d, RPC %d", restHz, uc.hz)
	}
	rpctest.Do(t, h, "GET", "/api/tasks/deadlines", "")
	restHz = uc.hz
	rpctest.Call(t, h, tasksv1connect.TaskServiceListDeadlinesProcedure, &tasksv1.ListDeadlinesRequest{}, &dl)
	if restHz != uc.hz {
		t.Errorf("default horizon: REST %d, RPC %d", restHz, uc.hz)
	}

	for _, month := range []string{"2026-10", ""} {
		target := "/api/tasks/activity"
		if month != "" {
			target += "?month=" + month
		}
		code, body = rpctest.Do(t, h, "GET", target, "")
		restMonth := uc.month
		var act tasksv1.GetActivityResponse
		rc, reason = rpctest.Call(t, h, tasksv1connect.TaskServiceGetActivityProcedure, &tasksv1.GetActivityRequest{Month: month}, &act)
		same(t, "GetActivity "+month, code, body, rc, reason, &act)
		if !restMonth.Equal(uc.month) {
			t.Errorf("month %q: REST %v, RPC %v", month, restMonth, uc.month)
		}
	}

	code, body = rpctest.Do(t, h, "GET", "/api/tasks/templates", "")
	var tpls tasksv1.ListTemplatesResponse
	rc, reason = rpctest.Call(t, h, tasksv1connect.TaskServiceListTemplatesProcedure, &tasksv1.ListTemplatesRequest{}, &tpls)
	same(t, "ListTemplates", code, body, rc, reason, &tpls)

	for _, tc := range []struct {
		rest string
		rpc  *tasksv1.SetTemplateRequest
	}{
		{`{"enabled":true,"first_due":"2026-12-01","cert_expires_on":"2028-03-01"}`,
			&tasksv1.SetTemplateRequest{Key: "elster_cert", Enabled: true, FirstDue: proto.String("2026-12-01"), CertExpiresOn: proto.String("2028-03-01")}},
		{`{"enabled":false}`, &tasksv1.SetTemplateRequest{Key: "elster_cert"}},
	} {
		code, body = rpctest.Do(t, h, "PUT", "/api/tasks/templates/elster_cert", tc.rest)
		restKey, restCh := uc.tplKey, uc.tplCh
		var st tasksv1.SetTemplateResponse
		rc, reason = rpctest.Call(t, h, tasksv1connect.TaskServiceSetTemplateProcedure, tc.rpc, &st)
		same(t, "SetTemplate "+tc.rest, code, body, rc, reason, st.GetTemplate())
		if restKey != uc.tplKey || !reflect.DeepEqual(restCh, uc.tplCh) {
			t.Errorf("SetTemplate %s: REST %s %+v, RPC %s %+v", tc.rest, restKey, restCh, uc.tplKey, uc.tplCh)
		}
	}
}

func TestContractWrites(t *testing.T) {
	ts := contractTasks()
	uc := &fakeUseCases{task: ts[0]}
	h := contractApp(t, uc)
	id := ts[0].ID.String()

	creates := []struct {
		rest string
		rpc  *tasksv1.CreateTaskRequest
	}{
		{`{"title":"Müll"}`, &tasksv1.CreateTaskRequest{Title: "Müll"}},
		{`{"title":"Müll","notes":"gelb","due":"2026-12-01","visibility":"household","recurrence":"monthly","recur_from":"completion",` +
			`"assignee":"partner","rotation":"alternate"}`,
			&tasksv1.CreateTaskRequest{Title: "Müll", Notes: "gelb", Due: proto.String("2026-12-01"),
				Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD, Recurrence: tasksv1.Recurrence_RECURRENCE_MONTHLY,
				RecurFrom: tasksv1.RecurFrom_RECUR_FROM_COMPLETION.Enum(), Assignee: tasksv1.Assignee_ASSIGNEE_PARTNER.Enum(),
				Rotation: tasksv1.Rotation_ROTATION_ALTERNATE.Enum()}},
		{`{"title":"Fenster","recurrence":"none","recur_every":2,"recur_unit":"week","visibility":"private"}`,
			&tasksv1.CreateTaskRequest{Title: "Fenster", Recurrence: tasksv1.Recurrence_RECURRENCE_NONE, RecurEvery: proto.Int32(2),
				RecurUnit: tasksv1.RecurUnit_RECUR_UNIT_WEEK.Enum(), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE}},
	}
	for _, tc := range creates {
		code, body := rpctest.Do(t, h, "POST", "/api/tasks", tc.rest)
		restIn := uc.in
		var out tasksv1.CreateTaskResponse
		rc, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceCreateTaskProcedure, tc.rpc, &out)
		same(t, "CreateTask "+tc.rest, code, body, rc, reason, out.GetTask())
		if !reflect.DeepEqual(restIn, uc.in) {
			t.Errorf("CreateTask %s: REST %+v, RPC %+v", tc.rest, restIn, uc.in)
		}
	}

	updates := []struct {
		rest string
		rpc  *tasksv1.UpdateTaskRequest
	}{
		{`{"status":"done"}`, &tasksv1.UpdateTaskRequest{Id: id, Status: tasksv1.TaskStatus_TASK_STATUS_DONE.Enum()}},
		{`{"title":"A","notes":"","due":"2026-12-24","visibility":"household","snoozed_until":"2026-12-20","priority":"high",` +
			`"recurrence":"custom","recur_every":3,"recur_unit":"day","recur_from":"due","assignee":"none","rotation":"none"}`,
			&tasksv1.UpdateTaskRequest{Id: id, Title: proto.String("A"), Notes: proto.String(""), Due: proto.String("2026-12-24"),
				Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum(), SnoozedUntil: proto.String("2026-12-20"),
				Priority: tasksv1.TaskPriority_TASK_PRIORITY_HIGH.Enum(), Recurrence: tasksv1.Recurrence_RECURRENCE_CUSTOM.Enum(),
				RecurEvery: proto.Int32(3), RecurUnit: tasksv1.RecurUnit_RECUR_UNIT_DAY.Enum(), RecurFrom: tasksv1.RecurFrom_RECUR_FROM_DUE.Enum(),
				Assignee: tasksv1.AssignTo_ASSIGN_TO_NONE.Enum(), Rotation: tasksv1.Rotation_ROTATION_NONE.Enum()}},
		{`{"clear_due":true,"clear_snooze":true,"swap":true,"skip":true,"recurrence":"none","assignee":"me"}`,
			&tasksv1.UpdateTaskRequest{Id: id, ClearDue: true, ClearSnooze: true, Swap: true, Skip: true,
				Recurrence: tasksv1.Recurrence_RECURRENCE_NONE.Enum(), Assignee: tasksv1.AssignTo_ASSIGN_TO_ME.Enum()}},
		{`{}`, &tasksv1.UpdateTaskRequest{Id: id}},
	}
	for _, tc := range updates {
		code, body := rpctest.Do(t, h, "PATCH", "/api/tasks/"+id, tc.rest)
		restPatch := uc.patch
		var out tasksv1.UpdateTaskResponse
		rc, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceUpdateTaskProcedure, tc.rpc, &out)
		same(t, "UpdateTask "+tc.rest, code, body, rc, reason, out.GetTask())
		if !reflect.DeepEqual(restPatch, uc.patch) {
			t.Errorf("UpdateTask %s: REST %+v, RPC %+v", tc.rest, restPatch, uc.patch)
		}
	}

	code, body := rpctest.Do(t, h, "DELETE", "/api/tasks/"+id, "")
	rc, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceDeleteTaskProcedure, &tasksv1.DeleteTaskRequest{Id: id}, &tasksv1.DeleteTaskResponse{})
	same(t, "DeleteTask", code, body, rc, reason, nil)
}

// The use cases' errors answer with the same code (REST problem.code = the ErrorDetail's reason)
// and HTTP status.
func TestContractErrors(t *testing.T) {
	ts := contractTasks()
	id := ts[0].ID.String()
	for _, err := range []error{ErrNotFound, ErrForbidden, fmt.Errorf("%w: recurrence", ErrInvalid)} {
		uc := &fakeUseCases{task: ts[0], err: err}
		h := contractApp(t, uc)
		calls := []struct {
			method, target, body string
			procedure            string
			req, resp            proto.Message
		}{
			{"GET", "/api/tasks", "", tasksv1connect.TaskServiceListTasksProcedure, &tasksv1.ListTasksRequest{}, &tasksv1.ListTasksResponse{}},
			{"GET", "/api/tasks/" + id, "", tasksv1connect.TaskServiceGetTaskProcedure, &tasksv1.GetTaskRequest{Id: id}, &tasksv1.GetTaskResponse{}},
			{"PATCH", "/api/tasks/" + id, `{"status":"done"}`, tasksv1connect.TaskServiceUpdateTaskProcedure,
				&tasksv1.UpdateTaskRequest{Id: id, Status: tasksv1.TaskStatus_TASK_STATUS_DONE.Enum()}, &tasksv1.UpdateTaskResponse{}},
			{"DELETE", "/api/tasks/" + id, "", tasksv1connect.TaskServiceDeleteTaskProcedure, &tasksv1.DeleteTaskRequest{Id: id}, &tasksv1.DeleteTaskResponse{}},
			{"POST", "/api/tasks", `{"title":"x"}`, tasksv1connect.TaskServiceCreateTaskProcedure, &tasksv1.CreateTaskRequest{Title: "x"}, &tasksv1.CreateTaskResponse{}},
			{"PUT", "/api/tasks/templates/schufa", `{"enabled":true}`, tasksv1connect.TaskServiceSetTemplateProcedure,
				&tasksv1.SetTemplateRequest{Key: "schufa", Enabled: true}, &tasksv1.SetTemplateResponse{}},
		}
		for _, c := range calls {
			code, body := rpctest.Do(t, h, c.method, c.target, c.body)
			rc, reason := rpctest.Call(t, h, c.procedure, c.req, c.resp)
			if code != rc || rpctest.Problem(t, body) != reason {
				t.Errorf("%v %s %s: REST %d %s, RPC %d %s", err, c.method, c.target, code, body, rc, reason)
			}
		}
	}
}

// Rules that REST leaves to the use case are checked before it on RPC, with a field violation
// (invalid_argument) where REST answers bad_request: the web app maps both to the form.
func TestRPCValidation(t *testing.T) {
	uc := &fakeUseCases{task: contractTasks()[0]}
	h := contractApp(t, uc)
	for _, req := range []proto.Message{
		&tasksv1.CreateTaskRequest{},
		&tasksv1.CreateTaskRequest{Title: "x", Due: proto.String("2026-02-30")},
		&tasksv1.UpdateTaskRequest{Id: "nope"},
		&tasksv1.UpdateTaskRequest{Id: uuid.NewString(), RecurEvery: proto.Int32(1000)},
		&tasksv1.ListTasksRequest{PageSize: 201},
		&tasksv1.GetActivityRequest{Month: "2026-13"},
		&tasksv1.SetTemplateRequest{Key: "Bad-Key"},
	} {
		procedure := "/lifeholder.tasks.v1.TaskService/" + map[string]string{
			"CreateTaskRequest": "CreateTask", "UpdateTaskRequest": "UpdateTask", "ListTasksRequest": "ListTasks",
			"GetActivityRequest": "GetActivity", "SetTemplateRequest": "SetTemplate"}[string(req.ProtoReflect().Descriptor().Name())]
		code, reason := rpctest.Call(t, h, procedure, req, &tasksv1.Task{})
		if code != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%T %v: %d %s", req, req, code, reason)
		}
	}
}
