package tasks

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The member-id fields of ADR 0008 §4 on TaskService: answers name the assignee, a round robin's
// turn order, the members of «who did what» and who switched a template on; requests assign to a
// member by id and set or clear a turn order.
func TestRPCMemberIDs(t *testing.T) {
	ts := contractTasks()
	third := uuid.New()
	ts[0].RotationMembers = []uuid.UUID{partner, me.UserID, third}
	uc := &fakeUseCases{task: ts[0],
		act: MonthActivity{Members: []MemberActivity{{UserID: me.UserID, Name: "A"}, {UserID: partner, Name: "B"}},
			Items: []DoneItem{{TaskID: ts[0].ID, Title: "Müll", CompletedAt: ts[0].CreatedAt, By: partner}}},
		tpls: []TemplateState{{Template: Template{Key: "descaling", Shared: true, Every: 3, Unit: UnitMonth, From: FromCompletion},
			Enabled: true, EnabledBy: partner}}}
	h := contractApp(t, uc)

	var got tasksv1.GetTaskResponse
	if code, reason := rpctest.Call(t, h, tasksv1connect.TaskServiceGetTaskProcedure, &tasksv1.GetTaskRequest{Id: ts[0].ID.String()}, &got); code != http.StatusOK {
		t.Fatalf("GetTask: %d %s", code, reason)
	}
	task := got.GetTask()
	if task.GetAssigneeMemberId() != partner.String() || task.GetAssignee() != tasksv1.Assignee_ASSIGNEE_OTHER {
		t.Errorf("assignee: %v %s", task.GetAssignee(), task.GetAssigneeMemberId())
	}
	if want := []string{partner.String(), me.UserID.String(), third.String()}; !slices.Equal(task.GetRotationMemberIds(), want) {
		t.Errorf("rotation members %v, want %v", task.GetRotationMemberIds(), want)
	}
	// Not assigned, no rotation: neither field.
	uc.task = ts[2]
	rpctest.Call(t, h, tasksv1connect.TaskServiceGetTaskProcedure, &tasksv1.GetTaskRequest{Id: ts[2].ID.String()}, &got)
	if got.GetTask().AssigneeMemberId != nil || len(got.GetTask().GetRotationMemberIds()) != 0 {
		t.Errorf("unassigned: %v", got.GetTask())
	}

	var act tasksv1.GetActivityResponse
	rpctest.Call(t, h, tasksv1connect.TaskServiceGetActivityProcedure, &tasksv1.GetActivityRequest{}, &act)
	if act.GetMembers()[1].GetMemberId() != partner.String() || act.GetItems()[0].GetByMemberId() != partner.String() {
		t.Errorf("activity: %v", &act)
	}
	var tpls tasksv1.ListTemplatesResponse
	rpctest.Call(t, h, tasksv1connect.TaskServiceListTemplatesProcedure, &tasksv1.ListTemplatesRequest{}, &tpls)
	if tpls.GetItems()[0].GetEnabledByMemberId() != partner.String() {
		t.Errorf("template: %v", &tpls)
	}

	var created tasksv1.CreateTaskResponse
	rpctest.Call(t, h, tasksv1connect.TaskServiceCreateTaskProcedure, &tasksv1.CreateTaskRequest{Title: "Bad",
		Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD, AssignToMemberId: proto.String(third.String()),
		Rotation: tasksv1.Rotation_ROTATION_ROUND_ROBIN.Enum(), RotationMemberIds: []string{third.String(), partner.String()}}, &created)
	if uc.in.AssignMemberID != third || uc.in.Rotation != RotationRoundRobin || !slices.Equal(uc.in.RotationMembers, []uuid.UUID{third, partner}) {
		t.Errorf("CreateTask: %+v", uc.in)
	}
	var updated tasksv1.UpdateTaskResponse
	rpctest.Call(t, h, tasksv1connect.TaskServiceUpdateTaskProcedure, &tasksv1.UpdateTaskRequest{Id: ts[0].ID.String(),
		Assignee: tasksv1.AssignTo_ASSIGN_TO_MEMBER.Enum(), AssignToMemberId: proto.String(third.String()),
		RotationMemberIds: []string{third.String()}}, &updated)
	if uc.patch.AssignMemberID != third || uc.patch.Assign == nil || *uc.patch.Assign != AssignMember ||
		!slices.Equal(uc.patch.RotationMembers, []uuid.UUID{third}) || uc.patch.ClearRotationMembers {
		t.Errorf("UpdateTask: %+v", uc.patch)
	}
	rpctest.Call(t, h, tasksv1connect.TaskServiceUpdateTaskProcedure, &tasksv1.UpdateTaskRequest{Id: ts[0].ID.String(),
		ClearRotationMembers: true}, &updated)
	if !uc.patch.ClearRotationMembers || uc.patch.RotationMembers != nil || uc.patch.AssignMemberID != uuid.Nil {
		t.Errorf("UpdateTask clear: %+v", uc.patch)
	}

	// A member id that is not a UUID is a field violation before the use case.
	for _, req := range []proto.Message{
		&tasksv1.CreateTaskRequest{Title: "x", AssignToMemberId: proto.String("nope")},
		&tasksv1.UpdateTaskRequest{Id: ts[0].ID.String(), RotationMemberIds: []string{"nope"}},
		&tasksv1.UpdateTaskRequest{Id: ts[0].ID.String(), RotationMemberIds: []string{third.String(), third.String()}},
	} {
		procedure := tasksv1connect.TaskServiceCreateTaskProcedure
		if _, ok := req.(*tasksv1.UpdateTaskRequest); ok {
			procedure = tasksv1connect.TaskServiceUpdateTaskProcedure
		}
		if code, reason := rpctest.Call(t, h, procedure, req, &tasksv1.Task{}); code != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%v: %d %s", req, code, reason)
		}
	}
}

// "The other member" with several other adults: REST answers bad_request, the RPC a field
// violation of the assignee with the rule tasks.ambiguous_member.
func TestRPCAmbiguousMember(t *testing.T) {
	uc := &fakeUseCases{task: contractTasks()[0], err: ErrAmbiguousMember}
	h := contractApp(t, uc)
	if code, body := rpctest.Do(t, h, "POST", "/api/tasks", `{"title":"x","visibility":"household","assignee":"partner"}`); code != http.StatusBadRequest ||
		rpctest.Problem(t, body) != "bad_request" || !strings.Contains(string(body), ReasonAmbiguousMember) {
		t.Errorf("REST: %d %s", code, body)
	}
	body, err := rpc.Codec().MarshalOptions.Marshal(&tasksv1.CreateTaskRequest{Title: "x",
		Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD, Assignee: tasksv1.Assignee_ASSIGNEE_OTHER.Enum()})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, tasksv1connect.TaskServiceCreateTaskProcedure, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Connect-Protocol-Version", "1")
	r.Header.Set("Origin", rpctest.Origin)
	r.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	out, _ := io.ReadAll(rec.Body)
	if rec.Code != http.StatusBadRequest || !strings.Contains(string(out), `"invalid_argument"`) {
		t.Fatalf("RPC: %d %s", rec.Code, out)
	}
	var e struct {
		Details []struct{ Type, Value string } `json:"details"`
	}
	if err := json.Unmarshal(out, &e); err != nil {
		t.Fatal(err)
	}
	var rules []string
	for _, d := range e.Details {
		if d.Type != "buf.validate.Violations" {
			continue
		}
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(d.Value, "="))
		if err != nil {
			t.Fatal(err)
		}
		var v validatepb.Violations
		if err := proto.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		for _, x := range v.GetViolations() {
			rules = append(rules, x.GetField().GetElements()[0].GetFieldName()+" "+x.GetRuleId())
		}
	}
	if !slices.Equal(rules, []string{"assignee " + ReasonAmbiguousMember}) {
		t.Errorf("RPC violations %v: %s", rules, out)
	}
}

// The new short names of the renamed values (ADR 0008 §7) read as the old ones, so the tasks module
// keeps working when tasks.proto declares them first.
func TestRenamedShortNames(t *testing.T) {
	if rotationName("round_robin") != RotationRoundRobin || rotationName("alternate") != RotationRoundRobin ||
		rotationName("none") != RotationNone {
		t.Error("rotation names")
	}
	for _, s := range []string{"partner", "member", "other"} {
		if assignName(s) != AssignMember {
			t.Errorf("assignee %s", s)
		}
	}
	if assignName("me") != AssignMe || assignName("none") != AssignNone {
		t.Error("assignee me/none")
	}
}
