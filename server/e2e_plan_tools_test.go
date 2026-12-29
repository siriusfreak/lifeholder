package server

import (
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestEndToEndPlanTools runs «План и капитал»'s agent tools in the composed binary over /mcp: each
// spouse's token reads what that spouse's pages show (B never A's private envelope), budget_status,
// networth_status, settle_balance and payroll_status answer with the server's envelope, and a write
// token's budget_plan_change on A's own envelope is a plan until apply_changes, which the page then
// shows.
func TestEndToEndPlanTools(t *testing.T) {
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
	alice.json("POST", "/api/budget/envelopes", strings.NewReader(
		`{"category_key":"groceries","amount":"400.00","rollover":false,"source":"shared","is_shared":true}`), "application/json", 201, nil)

	type created struct {
		Secret string `json:"secret"`
	}
	var aRW, bRO created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code rw","allow_write":true}`), "application/json", 201, &aRW)
	bob.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Bob"}`), "application/json", 201, &bRO)
	as, err := mcpSession(t, ctx, e.srv.URL, aRW.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	bs, err := mcpSession(t, ctx, e.srv.URL, bRO.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()

	read := func(s string) map[string]any {
		var out map[string]any
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			t.Fatalf("answer %q: %v", s, err)
		}
		if out["envelope"] == nil {
			t.Fatalf("no envelope: %s", s)
		}
		return out
	}
	ref := "budget_envelope:" + env.ID
	aText, isErr := callText(t, ctx, as, "budget_status", map[string]any{})
	if isErr || !strings.Contains(aText, ref) || !strings.Contains(aText, `"category":"Кафе и рестораны"`) {
		t.Fatalf("Anna's budget_status = %v %s", isErr, aText)
	}
	read(aText)
	bText, isErr := callText(t, ctx, bs, "budget_status", map[string]any{})
	if isErr || strings.Contains(bText, env.ID) || !strings.Contains(bText, "groceries") {
		t.Fatalf("Boris's budget_status = %v %s", isErr, bText)
	}
	for _, tool := range []string{"networth_status", "settle_balance", "payroll_status"} {
		for who, s := range map[string]*sdk.ClientSession{"Anna": as, "Boris": bs} {
			text, isErr := callText(t, ctx, s, tool, map[string]any{})
			if isErr {
				t.Fatalf("%s's %s: %s", who, tool, text)
			}
			read(text)
		}
	}
	if res, err := bs.CallTool(ctx, &sdk.CallToolParams{Name: "budget_plan_change", Arguments: map[string]any{"changes": []any{
		map[string]any{"envelope": ref, "amount": "1"}}}}); err == nil && !res.IsError {
		t.Fatal("a read-only token planned a budget change")
	}

	plan, isErr := callText(t, ctx, as, "budget_plan_change", map[string]any{"changes": []any{
		map[string]any{"envelope": ref, "amount": "150"}}})
	if isErr {
		t.Fatalf("budget_plan_change: %s", plan)
	}
	var p struct {
		Result struct {
			ProposalID string `json:"proposal_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(plan), &p); err != nil || p.Result.ProposalID == "" {
		t.Fatalf("plan = %s", plan)
	}
	var ov struct {
		Envelopes []struct {
			ID     string `json:"id"`
			Amount string `json:"amount"`
		} `json:"envelopes"`
	}
	amount := func() string {
		alice.json("GET", "/api/budget/overview", nil, "", 200, &ov)
		for _, x := range ov.Envelopes {
			if x.ID == env.ID {
				return x.Amount
			}
		}
		return ""
	}
	if got := amount(); got != "120.00" {
		t.Fatalf("the plan changed the envelope: %s", got)
	}
	if text, isErr := callText(t, ctx, as, "apply_changes", map[string]any{"proposal_ids": []string{p.Result.ProposalID}}); isErr {
		t.Fatalf("apply_changes: %s", text)
	}
	if got := amount(); got != "150.00" {
		t.Fatalf("after apply: %s", got)
	}
}
