package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// bearerTransport adds an MCP token to every request, as Claude Code does with --header.
type bearerTransport struct{ token string }

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

func mcpSession(t *testing.T, ctx context.Context, base, token string) (*sdk.ClientSession, error) {
	t.Helper()
	c := sdk.NewClient(&sdk.Implementation{Name: "e2e", Version: "1"}, nil)
	return c.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: base + "/mcp",
		HTTPClient: &http.Client{Transport: bearerTransport{token: token}}}, nil)
}

func callText(t *testing.T, ctx context.Context, s *sdk.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*sdk.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

// TestEndToEndMCP runs /mcp in the composed binary with the real tool registry: each spouse's
// token sees what that spouse sees in the app (B never A's private task), mail is off without
// allow_mail, a write tool only creates a proposal, every call is audited, and a revoked token is
// refused on the next request.
func TestEndToEndMCP(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	var task struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/tasks", strings.NewReader(`{"title":"Private MCP canary"}`), "application/json", 201, &task)

	type created struct {
		Token struct {
			ID        string `json:"id"`
			AllowMail bool   `json:"allow_mail"`
		} `json:"token"`
		Secret string `json:"secret"`
	}
	var aTok, bTok created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code"}`), "application/json", 201, &aTok)
	bob.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Desktop"}`), "application/json", 201, &bTok)
	if !strings.HasPrefix(aTok.Secret, "lhmcp_") || aTok.Token.AllowMail {
		t.Fatalf("token = %+v", aTok)
	}
	var list struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
		Path      string   `json:"path"`
		Tools     []string `json:"tools"`
		MailTools []string `json:"mail_tools"`
	}
	bob.json("GET", "/api/mcp/tokens", nil, "", 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID != bTok.Token.ID || list.Path != "/mcp" ||
		!slices.Contains(list.Tools, "list_tasks") || !slices.Contains(list.MailTools, "search_mail_extractions") ||
		!slices.Contains(list.MailTools, "read_mail") || slices.Contains(list.Tools, "read_mail") {
		t.Fatalf("bob's tokens = %+v", list)
	}
	// Tokens are private: Bob cannot revoke Alice's.
	bob.json("DELETE", "/api/mcp/tokens/"+aTok.Token.ID, nil, "", 404, nil)

	// No token, a wrong token: 401 before anything else.
	if _, err := mcpSession(t, ctx, e.srv.URL, "lhmcp_wrong"); err == nil {
		t.Fatal("a wrong token connected")
	}

	as, err := mcpSession(t, ctx, e.srv.URL, aTok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	tools, err := as.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]*sdk.Tool{}
	for _, tl := range tools.Tools {
		names[tl.Name] = tl
	}
	for _, want := range []string{"list_tasks", "query_transactions", "search_records", "propose_rule"} {
		if names[want] == nil {
			t.Errorf("tool %s missing from %v", want, tools.Tools)
		}
	}
	if names["search_mail_extractions"] != nil || names["read_mail"] != nil {
		t.Error("a token without allow_mail lists a mail tool")
	}
	if names["list_trips"] == nil {
		t.Error("list_trips missing")
	}
	if tl := names["list_tasks"]; tl != nil && (tl.Annotations == nil || !tl.Annotations.ReadOnlyHint) {
		t.Errorf("list_tasks annotations = %+v", tl.Annotations)
	}
	if tl := names["propose_rule"]; tl != nil && (tl.Annotations == nil || tl.Annotations.ReadOnlyHint) {
		t.Errorf("propose_rule annotations = %+v", tl.Annotations)
	}

	if out, isErr := callText(t, ctx, as, "list_tasks", map[string]any{}); isErr || !strings.Contains(out, "Private MCP canary") {
		t.Fatalf("alice list_tasks = %v %s", isErr, out)
	}
	bs, err := mcpSession(t, ctx, e.srv.URL, bTok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	if out, isErr := callText(t, ctx, bs, "list_tasks", map[string]any{}); isErr || strings.Contains(out, "Private MCP canary") ||
		strings.Contains(out, task.ID) {
		t.Fatalf("bob sees alice's private task: %v %s", isErr, out)
	}
	// search_records without allow_mail never searches mail.
	if out, isErr := callText(t, ctx, bs, "search_records", map[string]any{"query": "x", "kinds": []string{"email"}}); !isErr ||
		!strings.Contains(out, "mail") {
		t.Fatalf("search over mail without allow_mail = %v %s", isErr, out)
	}
	// Without kinds the search runs over every non-mail kind.
	if out, isErr := callText(t, ctx, bs, "search_records", map[string]any{"query": "canary"}); isErr {
		t.Fatalf("narrowed search failed: %s", out)
	}
	// Nor can it reach mail through a proposed rule (mail trigger or gmail.* step).
	if out, isErr := callText(t, ctx, bs, "propose_rule", map[string]any{"name": "Mail to tasks",
		"trigger_kind": "mail.email_received", "steps": []map[string]any{{"action": "task.create",
			"params": map[string]any{"title": "=payload.subject"}}}}); !isErr || !strings.Contains(out, "mail") {
		t.Fatalf("mail rule without allow_mail = %v %s", isErr, out)
	}

	// A write tool creates a proposal and nothing else.
	var rules struct {
		Items []json.RawMessage `json:"items"`
	}
	alice.json("GET", "/api/pipelines/rules", nil, "", 200, &rules)
	before := len(rules.Items)
	out, isErr := callText(t, ctx, as, "propose_rule", map[string]any{"name": "MCP rule",
		"trigger_kind": "finance.transaction_imported", "steps": []map[string]any{{"action": "task.create",
			"params": map[string]any{"title": "Check"}}}})
	if isErr || !strings.Contains(out, `"status":"proposed"`) {
		t.Fatalf("propose_rule = %v %s", isErr, out)
	}
	alice.json("GET", "/api/pipelines/rules", nil, "", 200, &rules)
	if len(rules.Items) != before {
		t.Fatalf("a proposal created a rule: %d → %d", before, len(rules.Items))
	}
	var proposals struct {
		Items []struct {
			Kind   string `json:"kind"`
			Origin string `json:"origin"`
		} `json:"items"`
	}
	alice.json("GET", "/api/actions?status=proposed", nil, "", 200, &proposals)
	// An MCP client's proposal is its own (origin mcp, bound to the token), as for every tool.
	if len(proposals.Items) != 1 || proposals.Items[0].Kind != "pipeline.create_rule" || proposals.Items[0].Origin != "mcp" {
		t.Fatalf("proposals = %+v", proposals)
	}

	// Audit: one mcp.tool_called per call, the tool name only, visible to the token's owner only.
	aliceScope := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}
	var calls []string
	err = e.db.InScope(ctx, aliceScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload::text FROM events WHERE kind = 'mcp.tool_called' AND subject_id = $1 ORDER BY created_at`,
			aTok.Token.ID)
		if err != nil {
			return err
		}
		calls, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(calls, []string{`{"tool": "list_tasks"}`, `{"tool": "propose_rule"}`}) {
		t.Fatalf("audit = %q", calls)
	}

	mcpWriteFlow(t, e, alice, bob, task.ID, aliceScope, as, bs)

	// Revoking takes effect on the next request.
	alice.json("DELETE", "/api/mcp/tokens/"+aTok.Token.ID, nil, "", 204, nil)
	if _, err := as.CallTool(ctx, &sdk.CallToolParams{Name: "list_tasks", Arguments: map[string]any{}}); err == nil {
		t.Fatal("a revoked token still works")
	}
	if _, isErr := callText(t, ctx, bs, "list_tasks", map[string]any{}); isErr {
		t.Fatal("revoking alice's token broke bob's")
	}
}

// mcpWriteFlow is the read-write MCP (§9.67) in the composed binary: a write token plans, applies,
// lists and reverts its own change; read-only tokens get no write tools; the spouse cannot apply the
// plan; run_job serves the allow-list only; the audit keeps the ids.
func mcpWriteFlow(t *testing.T, e *e2eEnv, alice, bob client, taskID string, aliceScope scope.Scope, ro, bobRO *sdk.ClientSession) {
	t.Helper()
	ctx := e.ctx
	type created struct {
		Token struct {
			ID         string `json:"id"`
			AllowWrite bool   `json:"allow_write"`
		} `json:"token"`
		Secret string `json:"secret"`
	}
	var rw, bobRW created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude Code rw","allow_write":true}`), "application/json", 201, &rw)
	bob.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Bob rw","allow_write":true}`), "application/json", 201, &bobRW)
	if !rw.Token.AllowWrite {
		t.Fatalf("rw token = %+v", rw)
	}
	names := func(s *sdk.ClientSession) map[string]*sdk.Tool {
		res, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]*sdk.Tool{}
		for _, tl := range res.Tools {
			out[tl.Name] = tl
		}
		return out
	}
	roTools := names(ro)
	for _, w := range []string{"plan_task_update", "plan_tax_findings", "plan_subscription_change", "plan_tax_purchases", "plan_tax_items",
		"plan_workdays", "plan_trip", "plan_fund_type", "plan_tax_person", "plan_job_applications", "apply_changes", "revert_change", "list_changes", "retry_jobs", "run_job"} {
		if roTools[w] != nil {
			t.Errorf("a read-only token lists %s", w)
		}
	}
	for _, r := range []string{"system_status", "list_tax_purchases", "tax_sheet", "workday_stats", "list_workdays", "list_trips"} {
		if roTools[r] == nil {
			t.Errorf("%s missing for a read-only token", r)
		}
	}
	ws, err := mcpSession(t, ctx, e.srv.URL, rw.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	wTools := names(ws)
	for _, w := range []string{"plan_task_update", "plan_transactions_edit", "plan_receipt_resolution", "apply_changes",
		"revert_change", "list_changes", "retry_jobs", "run_job", "system_status", "finance_health", "finance_review",
		"explain_receipt", "payroll_coverage", "discard_plans", "list_categories", "plan_tax_purchases", "plan_tax_items", "list_tax_purchases",
		"tax_sheet", "plan_workdays", "list_workdays", "list_trips", "plan_trip", "plan_fund_type", "plan_tax_person", "plan_job_applications"} {
		if wTools[w] == nil {
			t.Errorf("the write token misses %s", w)
		}
	}
	if a := wTools["apply_changes"]; a != nil && (a.Annotations == nil || a.Annotations.DestructiveHint == nil || !*a.Annotations.DestructiveHint) {
		t.Errorf("apply_changes annotations = %+v", a.Annotations)
	}
	// A read-only token calling a write tool by name fails like an unknown tool.
	if _, err := ro.CallTool(ctx, &sdk.CallToolParams{Name: "apply_changes", Arguments: map[string]any{"proposal_ids": []string{taskID}}}); err == nil {
		t.Fatal("a read-only token called apply_changes")
	}
	for _, guess := range []struct {
		name string
		args map[string]any
	}{
		{"plan_task_update", map[string]any{"items": []map[string]any{{"id": taskID, "op": "done"}}}},
		{"run_job", map[string]any{"job": "finance.match_receipts"}},
		{"retry_jobs", map[string]any{"kind": "finance.match_receipts"}},
		{"revert_change", map[string]any{"proposal_id": taskID}},
		{"discard_plans", map[string]any{"proposal_ids": []string{taskID}}},
		{"list_changes", map[string]any{}},
	} {
		if res, err := ro.CallTool(ctx, &sdk.CallToolParams{Name: guess.name, Arguments: guess.args}); err == nil && !res.IsError {
			t.Fatalf("a read-only token called %s", guess.name)
		}
	}

	taskStatus := func() string {
		var tk struct {
			Status string `json:"status"`
		}
		alice.json("GET", "/api/tasks/"+taskID, nil, "", 200, &tk)
		return tk.Status
	}
	out, isErr := callText(t, ctx, ws, "plan_task_update", map[string]any{"items": []map[string]any{{"id": taskID, "op": "done"}}})
	var wrapped struct {
		Result struct {
			ProposalID string `json:"proposal_id"`
			Status     string `json:"status"`
		} `json:"result"`
	}
	err = json.Unmarshal([]byte(out), &wrapped)
	plan := wrapped.Result
	if isErr || err != nil || plan.Status != "proposed" || !strings.Contains(out, "apply_changes") {
		t.Fatalf("plan_task_update = %v %s", isErr, out)
	}
	if taskStatus() != "open" {
		t.Fatal("planning changed the task")
	}
	// The spouse's write token cannot apply it.
	bw, err := mcpSession(t, ctx, e.srv.URL, bobRW.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer bw.Close()
	if out, isErr := callText(t, ctx, bw, "apply_changes", map[string]any{"proposal_ids": []string{plan.ProposalID}}); isErr ||
		!strings.Contains(out, `"refused"`) {
		t.Fatalf("bob applied alice's plan: %v %s", isErr, out)
	}
	// Nor withdraw it.
	if out, isErr := callText(t, ctx, bw, "discard_plans", map[string]any{"proposal_ids": []string{plan.ProposalID}}); isErr ||
		!strings.Contains(out, `"not_found"`) {
		t.Fatalf("bob discarded alice's plan: %v %s", isErr, out)
	}
	// Bob's plan on alice's private task fails.
	if _, isErr := callText(t, ctx, bw, "plan_task_update", map[string]any{"items": []map[string]any{{"id": taskID, "op": "done"}}}); !isErr {
		t.Fatal("bob planned on alice's private task")
	}
	out, isErr = callText(t, ctx, ws, "apply_changes", map[string]any{"proposal_ids": []string{plan.ProposalID}})
	if isErr || !strings.Contains(out, `"executed"`) || taskStatus() != "done" {
		t.Fatalf("apply_changes = %v %s (task %s)", isErr, out, taskStatus())
	}
	if out, _ := callText(t, ctx, ws, "apply_changes", map[string]any{"proposal_ids": []string{plan.ProposalID}}); !strings.Contains(out, "already_applied") {
		t.Fatalf("second apply = %s", out)
	}
	if out, isErr := callText(t, ctx, ws, "list_changes", map[string]any{}); isErr || !strings.Contains(out, plan.ProposalID) ||
		!strings.Contains(out, `"executed"`) {
		t.Fatalf("list_changes = %v %s", isErr, out)
	}
	// The spouse's write token neither sees nor reverts alice's change.
	if out, isErr := callText(t, ctx, bw, "list_changes", map[string]any{}); isErr || strings.Contains(out, plan.ProposalID) {
		t.Fatalf("bob's list_changes = %v %s", isErr, out)
	}
	if _, isErr := callText(t, ctx, bw, "revert_change", map[string]any{"proposal_id": plan.ProposalID}); !isErr || taskStatus() != "done" {
		t.Fatalf("bob reverted alice's change (task %s)", taskStatus())
	}
	// The plan shows in the app as an MCP proposal.
	var proposals struct {
		Items []struct {
			ID     string `json:"id"`
			Origin string `json:"origin"`
		} `json:"items"`
	}
	alice.json("GET", "/api/actions?status=executed", nil, "", 200, &proposals)
	if len(proposals.Items) != 1 || proposals.Items[0].ID != plan.ProposalID || proposals.Items[0].Origin != "mcp" {
		t.Fatalf("executed proposals = %+v", proposals)
	}
	if out, isErr := callText(t, ctx, ws, "revert_change", map[string]any{"proposal_id": plan.ProposalID}); isErr ||
		!strings.Contains(out, "reverted") || taskStatus() != "open" {
		t.Fatalf("revert_change = %v %s (task %s)", isErr, out, taskStatus())
	}

	// plan_workdays (§9.80): alice marks a week of leave, applies it with its dry-run preview, sees it
	// in list_workdays and reverts it; bob's list shows none of it.
	febVacation := func(s *sdk.ClientSession) string {
		out, isErr := callText(t, ctx, s, "list_workdays", map[string]any{"year": 2025, "month": 2, "kinds": []string{"vacation"}})
		if isErr {
			t.Fatalf("list_workdays = %s", out)
		}
		return out
	}
	out, isErr = callText(t, ctx, ws, "plan_workdays", map[string]any{"ranges": []map[string]any{
		{"from": "2025-02-03", "to": "2025-02-09", "kind": "vacation"}}})
	wrapped.Result.ProposalID = ""
	if err := json.Unmarshal([]byte(out), &wrapped); isErr || err != nil || wrapped.Result.Status != "proposed" ||
		!strings.Contains(out, `"home_office_after":0`) || strings.Contains(febVacation(ws), "2025-02-03") {
		t.Fatalf("plan_workdays = %v %s", isErr, out)
	}
	wd := wrapped.Result.ProposalID
	if out, isErr := callText(t, ctx, ws, "apply_changes", map[string]any{"proposal_ids": []string{wd}}); isErr ||
		!strings.Contains(out, `"executed"`) {
		t.Fatalf("apply plan_workdays = %v %s", isErr, out)
	}
	if got := febVacation(ws); !strings.Contains(got, "2025-02-03") || !strings.Contains(got, `"source":"correction"`) ||
		strings.Contains(got, "2025-02-08") {
		t.Fatalf("alice's vacation = %s", got)
	}
	if got := febVacation(bw); strings.Contains(got, "2025-02-03") {
		t.Fatalf("bob sees alice's vacation: %s", got)
	}
	if out, isErr := callText(t, ctx, ws, "revert_change", map[string]any{"proposal_id": wd}); isErr || !strings.Contains(out, "reverted") ||
		strings.Contains(febVacation(ws), "2025-02-03") {
		t.Fatalf("revert plan_workdays = %v %s", isErr, out)
	}

	// run_job: the allow-list only, the caller's own jobs.
	if out, isErr := callText(t, ctx, ws, "run_job", map[string]any{"job": "finance.match_receipts"}); isErr || !strings.Contains(out, `"queued":true`) {
		t.Fatalf("run_job = %v %s", isErr, out)
	}
	for _, bad := range []string{"finance.sync_account", "mail.sync", "river.trigger"} {
		if out, isErr := callText(t, ctx, ws, "run_job", map[string]any{"job": bad}); !isErr {
			t.Fatalf("run_job %s = %s", bad, out)
		}
	}
	if out, isErr := callText(t, ctx, ws, "system_status", map[string]any{}); isErr || !strings.Contains(out, "schema_version") ||
		strings.Contains(out, `"mail.`) {
		t.Fatalf("system_status = %v %s", isErr, out)
	}
	_ = bobRO

	// The audit keeps the ids an operator call acted on.
	var calls []string
	if err := e.db.InScope(ctx, aliceScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT payload::text FROM events WHERE kind = 'mcp.tool_called' AND subject_id = $1 ORDER BY created_at`,
			rw.Token.ID)
		if err != nil {
			return err
		}
		calls, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := `{"tool": "apply_changes", "proposal_ids": ["` + plan.ProposalID + `"]}`
	if !slices.Contains(calls, want) || !slices.Contains(calls, `{"tool": "run_job", "trigger": "finance.match_receipts"}`) {
		t.Fatalf("audit = %q", calls)
	}
}
