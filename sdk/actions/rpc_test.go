package actions_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	actionsv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1/actionsv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// app serves the REST routes and the ActionsService for one member, as the composition root does.
func (e decEnv) app(t *testing.T, s scope.Scope) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	withScope := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), s)))
		})
	}
	chain := httpx.Chain{withScope, httpx.CSRF(rpctest.Origin)}
	actions.Routes(mux, chain, e.svc, discard)
	srvs, err := rpc.New(rpc.Config{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	actionsv1connect.RegisterActionsServiceHandler(srvs.Public, actions.NewRPCServer(e.svc))
	if err := srvs.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	return mux
}

const svcPath = "/" + actionsv1connect.ActionsServiceName + "/"

func TestActionsServiceRPC(t *testing.T) {
	e := decSetup(t)
	anna, boris := e.app(t, e.h.A), e.app(t, e.h.B)
	own := e.task(t, e.h.A, scope.Private, "Steuer")
	shared := e.task(t, e.h.A, scope.Household, "Müll")
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: uuid.New(), ClientLabel: "Ноутбук Анны"})
	c1 := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: []uuid.UUID{own}, Status: "done"})
	c2 := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: []uuid.UUID{own, shared}, Status: "dismissed"})

	var list actionsv1.ListDecisionsResponse
	if code, reason := rpctest.Call(t, anna, svcPath+"ListDecisions", &actionsv1.ListDecisionsRequest{
		GroupBy: actionsv1.GroupBy_GROUP_BY_SESSION, PageSize: 1}, &list); code != http.StatusOK {
		t.Fatalf("list = %d %s", code, reason)
	}
	if list.GetTotal() != 2 || len(list.GetItems()) != 1 || list.GetPage().GetNextPageToken() == "" || len(list.GetGroups()) != 1 ||
		list.GetGroups()[0].GetClientLabel() != "Ноутбук Анны" || list.GetGroups()[0].GetSurface() != actionsv1.Surface_SURFACE_MCP {
		t.Fatalf("list = %v", &list)
	}
	var rest actionsv1.ListDecisionsResponse
	if code, _ := rpctest.Call(t, anna, svcPath+"ListDecisions", &actionsv1.ListDecisionsRequest{PageSize: 1,
		PageToken: list.GetPage().GetNextPageToken()}, &rest); code != http.StatusOK || len(rest.GetItems()) != 1 ||
		rest.GetItems()[0].GetId() == list.GetItems()[0].GetId() {
		t.Fatalf("page 2 = %d %v", code, &rest)
	}

	var got actionsv1.GetDecisionResponse
	if code, reason := rpctest.Call(t, anna, svcPath+"GetDecision", &actionsv1.GetDecisionRequest{Id: c2.ID.String()}, &got); code != http.StatusOK {
		t.Fatalf("get = %d %s", code, reason)
	}
	d := got.GetDecision()
	if d.GetRiskClass() != actionsv1.RiskClass_RISK_CLASS_C2 || d.GetApproval() != actionsv1.Approval_APPROVAL_HUMAN_IN_APP ||
		!d.GetShared() || d.GetOnlyShared() || len(d.GetDiff()) != 2 || d.GetSummary() == "" || d.GetParams() == nil ||
		!d.GetCan().GetApprove() || !d.GetAuthor().GetIsMe() || d.GetSessionId() != sess.String() ||
		!slices.Contains(d.GetRiskReasons(), actions.ReasonShared) || d.GetExpiresAt() == nil {
		t.Fatalf("decision = %v", d)
	}
	var sharedRow *actionsv1.DiffRow
	for _, r := range d.GetDiff() {
		if r.GetId() == shared.String() {
			sharedRow = r
		}
	}
	if sharedRow == nil || !sharedRow.GetShared() || sharedRow.GetRef() == nil || sharedRow.GetRef().GetId() != shared.String() ||
		sharedRow.GetRef().GetKindName() != sharedRow.GetEntity() || sharedRow.GetBefore() != "open" || sharedRow.GetAfter() != "dismissed" || sharedRow.GetLabel() != "Müll" {
		t.Fatalf("shared row = %v", sharedRow)
	}

	// The spouse: the shared view only; approving is not theirs.
	var theirs actionsv1.GetDecisionResponse
	if code, _ := rpctest.Call(t, boris, svcPath+"GetDecision", &actionsv1.GetDecisionRequest{Id: c2.ID.String()}, &theirs); code != http.StatusOK {
		t.Fatalf("spouse get = %d", code)
	}
	if td := theirs.GetDecision(); td.GetSummary() != "" || td.GetParams() != nil || len(td.GetDiff()) != 1 || td.GetSessionId() != "" ||
		td.GetAuthor().GetIsMe() || td.GetAuthor().GetClientLabel() != "" || !td.GetCan().GetObject() {
		t.Fatalf("spouse decision = %v", td)
	}
	if code, reason := rpctest.Call(t, boris, svcPath+"ApproveDecision", &actionsv1.ApproveDecisionRequest{Id: c2.ID.String()},
		&actionsv1.ApproveDecisionResponse{}); code != http.StatusNotFound || reason != "not_found" {
		t.Fatalf("spouse approve = %d %s", code, reason)
	}
	if code, reason := rpctest.Call(t, boris, svcPath+"GetDecision", &actionsv1.GetDecisionRequest{Id: c1.ID.String()},
		&actionsv1.GetDecisionResponse{}); code != http.StatusNotFound || reason != "not_found" {
		t.Fatalf("spouse reads a private plan = %d %s", code, reason)
	}
	var obj actionsv1.ObjectDecisionResponse
	if code, reason := rpctest.Call(t, boris, svcPath+"ObjectDecision", &actionsv1.ObjectDecisionRequest{Id: c2.ID.String(),
		Note: "lieber nicht"}, &obj); code != http.StatusOK || len(obj.GetDecision().GetReactions()) != 1 ||
		!obj.GetDecision().GetReactions()[0].GetByMe() {
		t.Fatalf("object = %d %s %v", code, reason, &obj)
	}
	if code, reason := rpctest.Call(t, boris, svcPath+"VetoDecision", &actionsv1.VetoDecisionRequest{Id: c2.ID.String()},
		&actionsv1.VetoDecisionResponse{}); code != http.StatusForbidden || reason != "not_owner" {
		t.Fatalf("veto of a C2 plan = %d %s", code, reason)
	}

	// Batch, reject with a note, approve, count.
	var batch actionsv1.BatchApproveDecisionsResponse
	if code, _ := rpctest.Call(t, anna, svcPath+"BatchApproveDecisions", &actionsv1.BatchApproveDecisionsRequest{
		Ids: []string{c1.ID.String(), c2.ID.String()}}, &batch); code != http.StatusOK || batch.GetResults()[0].GetError() != "" ||
		batch.GetResults()[0].GetStatus() != actionsv1.DecisionStatus_DECISION_STATUS_APPROVED || batch.GetResults()[1].GetError() != "objected" {
		t.Fatalf("batch = %d %v", code, &batch)
	}
	if code, reason := rpctest.Call(t, anna, svcPath+"RejectDecision", &actionsv1.RejectDecisionRequest{Id: c2.ID.String(),
		Note: "see https://example.test"}, &actionsv1.RejectDecisionResponse{}); code != http.StatusBadRequest {
		t.Fatalf("note with a link = %d %s", code, reason)
	}
	var rej actionsv1.RejectDecisionResponse
	if code, _ := rpctest.Call(t, anna, svcPath+"RejectDecision", &actionsv1.RejectDecisionRequest{Id: c2.ID.String(),
		Note: "Борис возражает"}, &rej); code != http.StatusOK || rej.GetDecision().GetDecisionNote() != "Борис возражает" ||
		rej.GetDecision().GetStatus() != actionsv1.DecisionStatus_DECISION_STATUS_REJECTED || !rej.GetDecision().GetDecidedByMe() ||
		rej.GetDecision().GetConsent() != actionsv1.Consent_CONSENT_APP {
		t.Fatalf("reject = %d %v", code, &rej)
	}
	var count actionsv1.CountDecisionsResponse
	if code, _ := rpctest.Call(t, anna, svcPath+"CountDecisions", &actionsv1.CountDecisionsRequest{}, &count); code != http.StatusOK ||
		count.GetTotal() != 0 {
		t.Fatalf("count = %d %v", code, &count)
	}

	// Revert with its report, after the job ran.
	e.execute(t, e.h.A, c1.ID)
	var rev actionsv1.RevertDecisionResponse
	if code, reason := rpctest.Call(t, anna, svcPath+"RevertDecision", &actionsv1.RevertDecisionRequest{Id: c1.ID.String()}, &rev); code != http.StatusOK {
		t.Fatalf("revert = %d %s", code, reason)
	}
	if rev.GetReport().GetReverted() != 1 || !slices.Equal(rev.GetReport().GetNotUndone(), []string{"notifications_sent"}) ||
		rev.GetDecision().GetStatus() != actionsv1.DecisionStatus_DECISION_STATUS_REVERTED || !rev.GetDecision().GetRevertedByMe() {
		t.Fatalf("revert = %v", &rev)
	}
	if code, reason := rpctest.Call(t, anna, svcPath+"RevertDecision", &actionsv1.RevertDecisionRequest{Id: c1.ID.String()},
		&actionsv1.RevertDecisionResponse{}); code != http.StatusConflict || reason != "conflict" {
		t.Fatalf("revert twice = %d %s", code, reason)
	}
	var rs actionsv1.RevertSessionResponse
	if code, _ := rpctest.Call(t, anna, svcPath+"RevertSession", &actionsv1.RevertSessionRequest{SessionId: sess.String()}, &rs); code != http.StatusOK ||
		rs.GetReport().GetReverted() != 0 || len(rs.GetResults()) != 0 {
		t.Fatalf("revert session = %d %v", code, &rs)
	}
	if code, _ := rpctest.Call(t, boris, svcPath+"RevertSession", &actionsv1.RevertSessionRequest{SessionId: sess.String()},
		&actionsv1.RevertSessionResponse{}); code != http.StatusNotFound {
		t.Fatalf("spouse reverts the session = %d", code)
	}
	if code, _ := rpctest.Call(t, anna, svcPath+"GetDecision", &actionsv1.GetDecisionRequest{Id: "nope"},
		&actionsv1.GetDecisionResponse{}); code != http.StatusBadRequest {
		t.Fatalf("bad id = %d", code)
	}

	// REST keeps working for today's clients and now carries the server's diff and class.
	code, body := rpctest.Do(t, anna, http.MethodGet, "/api/actions", "")
	if code != http.StatusOK {
		t.Fatalf("REST list = %d %s", code, body)
	}
	var restList struct {
		Items []struct {
			ID        string            `json:"id"`
			RiskClass string            `json:"risk_class"`
			Diff      []actions.DiffRow `json:"diff"`
			Summary   string            `json:"summary"`
			Consent   string            `json:"consent"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &restList); err != nil {
		t.Fatal(err)
	}
	for _, it := range restList.Items {
		if it.ID == c2.ID.String() && (it.RiskClass != "C2" || len(it.Diff) != 2 || it.Consent != "app" || !strings.Contains(it.Summary, "agent")) {
			t.Fatalf("REST item = %+v", it)
		}
	}
}
