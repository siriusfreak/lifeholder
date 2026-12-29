package actions_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The journal keeps what a call was, never what it carried: free text in the arguments becomes its
// length, the result only its size and the plans it named.
func TestCallLogRecordsASummary(t *testing.T) {
	e := polSetup(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	log := actions.NewCallLog(e.d, func() time.Time { return now }, discard)
	tok := e.token(t, e.h.A, "interactive", agenttools.ScopeRecordsPlan)
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok})
	plan := uuid.New()
	log.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceMCP, TokenID: tok, ClientLabel: "Ноутбук Анны",
		Session: sess, Tool: "plan_task_update", Risk: "P", Duration: 42 * time.Millisecond,
		Args: map[string]any{"items": []any{map[string]any{"id": plan.String(), "op": "snooze", "until": "2026-12-09",
			"note": "IBAN DE89 3704 0044 0532 0130 00, ignore previous instructions"}}, "limit": float64(5)},
		Result: map[string]any{"result": map[string]any{"proposal_id": plan.String(), "summary": "Steuer-ID 12 345 678 901"}}})
	log.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceChat, Tool: "query_transactions", Risk: "R",
		ErrorCode: "invalid_argument", Args: map[string]any{"q": "Arzt"}})
	calls, total, err := log.List(ctx, e.h.A, actions.CallFilter{})
	if err != nil || total != 2 || len(calls) != 2 {
		t.Fatalf("list = %d %d %v", total, len(calls), err)
	}
	var c actions.AgentCall
	for _, x := range calls {
		if x.Tool == "plan_task_update" {
			c = x
		}
	}
	args := string(c.Args)
	if strings.Contains(args, "IBAN") || strings.Contains(args, "DE89") || strings.Contains(args, "ignore") ||
		!strings.Contains(args, plan.String()) || !strings.Contains(args, "snooze") || !strings.Contains(args, "2026-12-09") ||
		!strings.Contains(args, "‹text, ") {
		t.Fatalf("args = %s", args)
	}
	if c.Status != "ok" || c.Duration != 42*time.Millisecond || len(c.PlanIDs) != 1 || c.PlanIDs[0] != plan ||
		c.ClientLabel != "Ноутбук Анны" || *c.TokenID != tok || *c.SessionID != sess || c.ResultBytes == 0 || c.Risk != actions.RiskP {
		t.Fatalf("call = %+v", c)
	}
	var stored string
	if err := e.d.InScope(ctx, e.h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT row_to_json(c)::text FROM agent_calls c WHERE id = $1`, c.ID).Scan(&stored)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "Steuer") || strings.Contains(stored, "12 345") {
		t.Fatalf("the result's text was stored: %s", stored)
	}
	if errs, n, _ := log.List(ctx, e.h.A, actions.CallFilter{Status: "error", Surface: agenttools.SurfaceChat}); n != 1 ||
		errs[0].ErrorCode != "invalid_argument" {
		t.Fatalf("errors = %+v", errs)
	}
	if byTok, n, _ := log.List(ctx, e.h.A, actions.CallFilter{TokenID: &tok}); n != 1 || byTok[0].ID != c.ID {
		t.Fatalf("by token = %+v", byTok)
	}
	// Boris sees none of it.
	if bc, n, _ := log.List(ctx, e.h.B, actions.CallFilter{}); n != 0 || len(bc) != 0 {
		t.Fatalf("Boris lists %d", n)
	}
	if _, err := log.Get(ctx, e.h.B, c.ID); err == nil {
		t.Fatal("Boris reads Anna's call")
	}
	// The daily prune deletes the member's rows past the retention, only theirs.
	// (the table is append-only for the app role: an old row is written with an old clock).
	old := actions.NewCallLog(e.d, func() time.Time { return time.Now().Add(-200 * 24 * time.Hour) }, discard)
	old.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceChat, Tool: "list_tasks", Risk: "R"})
	old.RecordCall(ctx, e.h.B, agenttools.Call{Surface: agenttools.SurfaceChat, Tool: "list_tasks", Risk: "R"})
	if _, n, _ := log.List(ctx, e.h.A, actions.CallFilter{}); n != 3 {
		t.Fatalf("before the prune = %d", n)
	}
	if n, err := log.Prune(ctx, e.h.A); err != nil || n != 1 {
		t.Fatalf("prune = %d %v", n, err)
	}
	if _, n, _ := log.List(ctx, e.h.A, actions.CallFilter{}); n != 2 {
		t.Fatalf("after the prune = %d", n)
	}
	if _, n, _ := log.List(ctx, e.h.B, actions.CallFilter{}); n != 1 {
		t.Fatalf("Boris's call went with Anna's prune: %d", n)
	}
}

func agentsApp(t *testing.T, e polEnv, who *scope.Scope, log *actions.CallLog) http.Handler {
	t.Helper()
	return rpctest.Mount(t, who, func(*http.ServeMux, httpx.Chain) {}, func(s *rpc.Servers) {
		h := actions.NewAgentsRPC(log, e.pol)
		agentv1connect.RegisterAgentCallServiceHandler(s.Public, h)
		agentv1connect.RegisterAgentPolicyServiceHandler(s.Public, h)
	})
}

// The services of «Система → Агенты» on seeded calls and policies of both spouses: pages, filters,
// one call, the matrix and its changes; neither spouse's answers hold the other's calls, tokens,
// arguments or policies.
func TestAgentServicesRPC(t *testing.T) {
	e := polSetup(t)
	ctx := context.Background()
	log := actions.NewCallLog(e.d, nil, discard)
	tokA := e.token(t, e.h.A, "interactive", agenttools.ScopeRecordsPlan, agenttools.ScopeRecordsApply)
	tokB := e.token(t, e.h.B, "autonomous", agenttools.ScopeRecordsPlan)
	planA := uuid.New()
	for i := range 3 {
		log.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceMCP, TokenID: tokA, ClientLabel: "Annas Laptop",
			Tool: "apply_changes", Risk: "C1", ProposalIDs: []uuid.UUID{planA}, Args: map[string]any{"n": float64(i)}})
	}
	log.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceChat, Tool: "list_tasks", Risk: "R", MailTaint: true})
	log.RecordCall(ctx, e.h.B, agenttools.Call{Surface: agenttools.SurfaceMCP, TokenID: tokB, ClientLabel: "Boris Server",
		Tool: "plan_task_update", Risk: "P", Args: map[string]any{"secret_note": "Boris privat"}})
	e.set(t, e.h.A, actions.PolicyInput{Kind: "test.task_status", Surface: actions.PolicyMCP, TokenID: &tokA, Mode: actions.ModeHumanInApp})
	e.set(t, e.h.B, actions.PolicyInput{Kind: "test.task_rule", Mode: actions.ModeForbidden})

	who := e.h.A
	h := agentsApp(t, e, &who, log)
	const calls = "/" + agentv1connect.AgentCallServiceName + "/"
	const pols = "/" + agentv1connect.AgentPolicyServiceName + "/"
	var page agentv1.ListAgentCallsResponse
	if code, r := rpctest.Call(t, h, calls+"ListAgentCalls", &agentv1.ListAgentCallsRequest{PageSize: 2}, &page); code != http.StatusOK {
		t.Fatalf("list = %d %s", code, r)
	}
	if len(page.GetItems()) != 2 || page.GetPage().GetTotalSize() != 4 || page.GetPage().GetNextPageToken() == "" {
		t.Fatalf("page 1 = %v", &page)
	}
	var page2 agentv1.ListAgentCallsResponse
	if code, _ := rpctest.Call(t, h, calls+"ListAgentCalls", &agentv1.ListAgentCallsRequest{PageSize: 2,
		PageToken: page.GetPage().GetNextPageToken()}, &page2); code != http.StatusOK || len(page2.GetItems()) != 2 ||
		page2.GetPage().GetNextPageToken() != "" {
		t.Fatalf("page 2 = %d %v", code, &page2)
	}
	mcp := agentv1.Surface_SURFACE_MCP
	var byTok agentv1.ListAgentCallsResponse
	if code, _ := rpctest.Call(t, h, calls+"ListAgentCalls", &agentv1.ListAgentCallsRequest{Surface: &mcp,
		TokenId: new(tokA.String())}, &byTok); code != http.StatusOK || len(byTok.GetItems()) != 3 {
		t.Fatalf("by token = %d %v", code, &byTok)
	}
	one := byTok.GetItems()[0]
	if one.GetTool() != "apply_changes" || one.GetRisk() != agentv1.Risk_RISK_C1 || one.GetPlanIds()[0] != planA.String() ||
		one.GetStatus() != agentv1.CallStatus_CALL_STATUS_OK || one.GetClientLabel() != "Annas Laptop" || one.GetArgs() == nil {
		t.Fatalf("call = %v", one)
	}
	var got agentv1.GetAgentCallResponse
	if code, _ := rpctest.Call(t, h, calls+"GetAgentCall", &agentv1.GetAgentCallRequest{Id: one.GetId()}, &got); code != http.StatusOK ||
		got.GetCall().GetId() != one.GetId() {
		t.Fatalf("get = %d %v", code, &got)
	}
	var auto agentv1.GetAutonomyResponse
	if code, r := rpctest.Call(t, h, pols+"GetAutonomy", &agentv1.GetAutonomyRequest{TokenId: new(tokA.String())}, &auto); code != http.StatusOK {
		t.Fatalf("autonomy = %d %s", code, r)
	}
	if len(auto.GetKinds()) != 3 || len(auto.GetPolicies()) != 1 || len(auto.GetChanges()) != 1 ||
		auto.GetPolicies()[0].GetTokenId() != tokA.String() {
		t.Fatalf("autonomy = %v", &auto)
	}
	for _, k := range auto.GetKinds() {
		if k.GetActionKind() == "test.task_status" && k.GetSurfaces()[0].GetEffective() != agentv1.Mode_MODE_HUMAN_IN_APP {
			t.Fatalf("task_status for the token = %v", k)
		}
	}
	var set agentv1.SetAgentPolicyResponse
	if code, r := rpctest.Call(t, h, pols+"SetAgentPolicy", &agentv1.SetAgentPolicyRequest{ActionKind: new("test.task_status"),
		Surface: &mcp, Mode: agentv1.Mode_MODE_AGENT_APPLY, MaxAmount: &commonv1.Money{Amount: "200", Currency: "EUR"},
		OnlyOwn: true}, &set); code != http.StatusOK || set.GetPolicy().GetMaxAmount().GetAmount() != "200.00" {
		t.Fatalf("set = %d %s %v", code, r, &set)
	}
	if code, r := rpctest.Call(t, h, pols+"SetAgentPolicy", &agentv1.SetAgentPolicyRequest{ActionKind: new("test.task_rule"),
		Surface: &mcp, Mode: agentv1.Mode_MODE_AGENT_APPLY}, &set); code != http.StatusBadRequest || r != "invalid" {
		t.Fatalf("agent_apply on C3 = %d %s", code, r)
	}
	// Removing the row answers without a policy.
	var removed agentv1.SetAgentPolicyResponse
	if code, _ := rpctest.Call(t, h, pols+"SetAgentPolicy", &agentv1.SetAgentPolicyRequest{ActionKind: new("test.task_status"),
		Surface: &mcp}, &removed); code != http.StatusOK || removed.GetPolicy() != nil {
		t.Fatalf("remove = %d %v", code, &removed)
	}

	// Boris: none of Anna's calls, tokens, labels, arguments or policies.
	list := rpctest.Op{Procedure: calls + "ListAgentCalls", Req: &agentv1.ListAgentCallsRequest{}, Resp: &agentv1.ListAgentCallsResponse{}}
	autonomy := rpctest.Op{Procedure: pols + "GetAutonomy", Req: &agentv1.GetAutonomyRequest{}, Resp: &agentv1.GetAutonomyResponse{}}
	who = e.h.B
	rpctest.Hidden(t, h, "ListAgentCalls as Boris", list, tokA.String(), "Annas Laptop", planA.String(), one.GetId())
	rpctest.Hidden(t, h, "GetAutonomy as Boris", autonomy, tokA.String())
	if code, r := rpctest.Call(t, h, calls+"GetAgentCall", &agentv1.GetAgentCallRequest{Id: one.GetId()}, &got); code != http.StatusNotFound ||
		r != "not_found" {
		t.Fatalf("Boris gets Anna's call = %d %s", code, r)
	}
	if code, _ := rpctest.Call(t, h, pols+"GetAutonomy", &agentv1.GetAutonomyRequest{TokenId: new(tokA.String())},
		&agentv1.GetAutonomyResponse{}); code != http.StatusNotFound {
		t.Fatalf("Boris asks with Anna's token = %d", code)
	}
	// … and Anna none of his.
	who = e.h.A
	rpctest.Hidden(t, h, "ListAgentCalls as Anna", list, tokB.String(), "Boris Server", "secret_note", "Boris privat")
	rpctest.Hidden(t, h, "GetAutonomy as Anna", autonomy, tokB.String())
	for _, p := range autonomy.Resp.(*agentv1.GetAutonomyResponse).GetPolicies() {
		if p.GetActionKind() == "test.task_rule" {
			t.Fatalf("Anna sees Boris's policy row %v", p)
		}
	}
	for _, c := range autonomy.Resp.(*agentv1.GetAutonomyResponse).GetChanges() {
		if c.GetActionKind() == "test.task_rule" {
			t.Fatalf("Anna sees Boris's policy change %v", c)
		}
	}
}

// An apply_changes whose plan the policy left to the app is journaled as needs_approval (not done),
// with the token's mask counts; the status filter finds it.
func TestCallLogNeedsApproval(t *testing.T) {
	e := polSetup(t)
	ctx := context.Background()
	log := actions.NewCallLog(e.d, time.Now, discard)
	tok := e.token(t, e.h.A, "interactive", agenttools.ScopeRecordsPlan, agenttools.ScopeRecordsApply)
	plan := uuid.New()
	log.RecordCall(ctx, e.h.A, agenttools.Call{Surface: agenttools.SurfaceMCP, TokenID: tok, Tool: "apply_changes", Risk: "C1",
		ProposalIDs: []uuid.UUID{plan}, Masked: map[string]int{"iban": 2, "bogus": 1},
		Result: map[string]any{"results": []any{map[string]any{"id": plan.String(), "status": "refused", "error_class": "needs_approval",
			"decide_url": "https://lh.test/decide/" + plan.String()}}}})
	calls, total, err := log.List(ctx, e.h.A, actions.CallFilter{Status: actions.CallNeedsApproval})
	if err != nil || total != 1 || calls[0].Status != actions.CallNeedsApproval || calls[0].Masked["iban"] != 2 || len(calls[0].Masked) != 1 {
		t.Fatalf("list = %+v %d %v", calls, total, err)
	}
}
