package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

// agentRPC calls a Connect procedure of the Public server with a JSON body as c; it returns the
// status and the body.
func agentRPC(t *testing.T, c client, procedure, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+procedure, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", e2eOrigin)
	req.Header.Set("X-Lifeholder-CSRF", "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// TestEndToEndAgentPolicyAndJournal runs «Система → Агенты» in the composed binary: the person's
// autonomy policy decides what Anna's MCP token may plan and apply (forbidden: no plan; human in the
// app: the plan and the refused apply carry the server's /decide/ link), an autonomous plan-only
// token never sees apply_changes and its plans wait for the app, and every call lands in Anna's call
// journal, which Boris cannot read.
func TestEndToEndAgentPolicyAndJournal(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)
	var env struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/budget/envelopes", strings.NewReader(
		`{"category_key":"dining","amount":"120.00","rollover":false,"source":"mine","is_shared":false}`), "application/json", 201, &env)
	type created struct {
		Token struct {
			ID     string   `json:"id"`
			Scopes []string `json:"scopes"`
			Mode   string   `json:"mode"`
		} `json:"token"`
		Secret string `json:"secret"`
	}
	var rw, auto created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Ноутбук Анны","allow_write":true}`), "application/json", 201, &rw)
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code · сервер","scopes":["records:plan"],"mode":"autonomous"}`),
		"application/json", 201, &auto)
	if rw.Token.Mode != "interactive" || len(rw.Token.Scopes) != 4 || auto.Token.Mode != "autonomous" || len(auto.Token.Scopes) != 2 {
		t.Fatalf("tokens = %+v %+v", rw.Token, auto.Token)
	}
	as, err := mcpSession(t, ctx, e.srv.URL, rw.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	ref := "budget_envelope:" + env.ID
	plan := func(amount string) (map[string]any, bool) {
		text, isErr := callText(t, ctx, as, "budget_plan_change", map[string]any{"changes": []any{
			map[string]any{"envelope": ref, "amount": amount}}})
		var out map[string]any
		_ = json.Unmarshal([]byte(text), &out)
		return out, isErr
	}
	// The default: C1 on her own envelope, no link, applied in the conversation.
	p, isErr := plan("130")
	res, _ := p["result"].(map[string]any)
	if isErr || res["decide_url"] != nil || res["proposal_id"] == nil {
		t.Fatalf("default plan = %v", p)
	}
	if text, isErr := callText(t, ctx, as, "apply_changes", map[string]any{"proposal_ids": []any{res["proposal_id"]}}); isErr ||
		!strings.Contains(text, `"executed"`) {
		t.Fatalf("apply = %s", text)
	}

	// Forbidden for MCP: nothing is planned.
	if code, b := agentRPC(t, alice, "/lifeholder.agent.v1.AgentPolicyService/SetAgentPolicy",
		`{"action_kind":"budget.change","surface":"SURFACE_MCP","mode":"MODE_FORBIDDEN"}`); code != http.StatusOK {
		t.Fatalf("set forbidden = %d %s", code, b)
	}
	text, isErr := callText(t, ctx, as, "budget_plan_change", map[string]any{"changes": []any{
		map[string]any{"envelope": ref, "amount": "140"}}})
	if !isErr || !strings.Contains(text, `"forbidden_scope"`) || !strings.Contains(text, "Автономия") {
		t.Fatalf("forbidden plan = %v %s", isErr, text)
	}
	// Only in the app: the plan and the refused apply carry the server's decide link.
	if code, b := agentRPC(t, alice, "/lifeholder.agent.v1.AgentPolicyService/SetAgentPolicy",
		`{"action_kind":"budget.change","surface":"SURFACE_MCP","mode":"MODE_HUMAN_IN_APP"}`); code != http.StatusOK {
		t.Fatalf("set human_in_app = %d %s", code, b)
	}
	p, isErr = plan("150")
	res, _ = p["result"].(map[string]any)
	id, _ := res["proposal_id"].(string)
	if isErr || res["decide_url"] != e2eOrigin+"/decide/"+id {
		t.Fatalf("human_in_app plan = %v", p)
	}
	text, _ = callText(t, ctx, as, "apply_changes", map[string]any{"proposal_ids": []string{id}})
	if !strings.Contains(text, `"needs_approval"`) || !strings.Contains(text, `"decide_url":"`+e2eOrigin+"/decide/"+id) {
		t.Fatalf("apply of an app-only plan = %s", text)
	}

	// The autonomous plan-only token: no apply_changes, its plans wait for the app.
	bs, err := mcpSession(t, ctx, e.srv.URL, auto.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	tools, err := bs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if tl.Name == "apply_changes" || tl.Name == "revert_change" || tl.Name == "run_job" {
			t.Fatalf("the plan-only token lists %s", tl.Name)
		}
	}
	if !strings.Contains(bs.InitializeResult().Instructions, "does not apply them") {
		t.Fatalf("instructions = %s", bs.InitializeResult().Instructions)
	}
	// Back to the default: the interactive token would apply, the autonomous one still waits.
	if code, b := agentRPC(t, alice, "/lifeholder.agent.v1.AgentPolicyService/SetAgentPolicy",
		`{"action_kind":"budget.change","surface":"SURFACE_MCP"}`); code != http.StatusOK {
		t.Fatalf("remove the row = %d %s", code, b)
	}
	text, isErr = callText(t, ctx, bs, "budget_plan_change", map[string]any{"changes": []any{
		map[string]any{"envelope": ref, "amount": "160"}}})
	var ap struct {
		Result struct {
			ProposalID string `json:"proposal_id"`
			DecideURL  string `json:"decide_url"`
		} `json:"result"`
	}
	if isErr || json.Unmarshal([]byte(text), &ap) != nil || ap.Result.DecideURL != e2eOrigin+"/decide/"+ap.Result.ProposalID {
		t.Fatalf("autonomous plan = %v %s", isErr, text)
	}

	// The journal: Anna's calls with the refusal's code; Boris sees none of them.
	code, b := agentRPC(t, alice, "/lifeholder.agent.v1.AgentCallService/ListAgentCalls", `{"page_size":50}`)
	if code != http.StatusOK {
		t.Fatalf("journal = %d %s", code, b)
	}
	var journal struct {
		Items []struct {
			ID          string   `json:"id"`
			Tool        string   `json:"tool"`
			Status      string   `json:"status"`
			ErrorCode   string   `json:"error_code"`
			TokenID     string   `json:"token_id"`
			ClientLabel string   `json:"client_label"`
			PlanIDs     []string `json:"plan_ids"`
		} `json:"items"`
	}
	if err := json.Unmarshal(b, &journal); err != nil {
		t.Fatal(err)
	}
	var refused, applied bool
	for _, c := range journal.Items {
		refused = refused || (c.Tool == "budget_plan_change" && c.ErrorCode == "forbidden_scope" && c.TokenID == rw.Token.ID)
		applied = applied || (c.Tool == "apply_changes" && len(c.PlanIDs) == 1 && c.ClientLabel == "Ноутбук Анны")
	}
	if !refused || !applied || len(journal.Items) < 6 {
		t.Fatalf("journal = %s", b)
	}
	code, b = agentRPC(t, bob, "/lifeholder.agent.v1.AgentCallService/ListAgentCalls", `{}`)
	if code != http.StatusOK || strings.Contains(string(b), rw.Token.ID) || strings.Contains(string(b), "Ноутбук Анны") ||
		strings.Contains(string(b), journal.Items[0].ID) {
		t.Fatalf("Boris's journal = %d %s", code, b)
	}
	if code, _ := agentRPC(t, bob, "/lifeholder.agent.v1.AgentCallService/GetAgentCall", `{"id":"`+journal.Items[0].ID+`"}`); code != http.StatusNotFound {
		t.Fatalf("Boris reads Anna's call = %d", code)
	}
	code, b = agentRPC(t, bob, "/lifeholder.agent.v1.AgentPolicyService/GetAutonomy", `{}`)
	if code != http.StatusOK || strings.Contains(string(b), `"policies":[{`) {
		t.Fatalf("Boris's autonomy = %d %s", code, b)
	}
}
