package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// mcpToken signs an access token of the MCP OAuth client (§9.70): aud and azp lifeholder-mcp, the
// realm role, as Keycloak issues it to Claude Code.
func (f *oidcFake) mcpToken(t *testing.T, sub string) string {
	t.Helper()
	now := time.Now()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": f.srv.URL, "aud": "lifeholder-mcp", "azp": "lifeholder-mcp", "sub": sub, "scope": "openid offline_access",
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"realm_access": map[string]any{"roles": []string{"lifeholder", "offline_access"}},
	})
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(f.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func postMCP(t *testing.T, base, token string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

// TestEndToEndMCPOAuth signs in to /mcp with Keycloak access tokens in the composed binary: the
// challenge and the protected resource metadata, no binding through MCP, a read-only row per member
// and client on first use, the owner's allow_write served on the next request and its plans bound
// to that row, the spouse's own row, blocking, and web tokens refused at /mcp.
func TestEndToEndMCPOAuth(t *testing.T) {
	e := newE2E(t, "MCP_OAUTH_ENABLED", "true")
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx

	// Discovery: 401 names the metadata, which names Keycloak.
	resp := postMCP(t, e.srv.URL, "")
	if h := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 401 ||
		!strings.Contains(h, `resource_metadata="`+e2eOrigin+`/.well-known/oauth-protected-resource"`) {
		t.Fatalf("no token: %d %q", resp.StatusCode, h)
	}
	for _, p := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		r, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Resource             string   `json:"resource"`
			AuthorizationServers []string `json:"authorization_servers"`
		}
		err = json.NewDecoder(r.Body).Decode(&doc)
		_ = r.Body.Close()
		if err != nil || r.StatusCode != 200 || doc.Resource != e2eOrigin+"/mcp" || len(doc.AuthorizationServers) != 1 ||
			doc.AuthorizationServers[0] != e.idp.srv.URL {
			t.Fatalf("%s: %d %+v %v", p, r.StatusCode, doc, err)
		}
	}

	// Before Anna signed in to the app her sub is bound to nobody: MCP never binds (403).
	if resp := postMCP(t, e.srv.URL, e.idp.mcpToken(t, "sub-anna")); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unbound sub: %d, want 403", resp.StatusCode)
	}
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
	aliceScope := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}

	// A web token is not an MCP token.
	if resp := postMCP(t, e.srv.URL, alice.token); resp.StatusCode != 401 {
		t.Fatalf("web token at /mcp: %d", resp.StatusCode)
	}

	var task struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/tasks", strings.NewReader(`{"title":"OAuth MCP canary"}`), "application/json", 201, &task)

	as, err := mcpSession(t, ctx, e.srv.URL, e.idp.mcpToken(t, "sub-anna"))
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	names := func(s *sdk.ClientSession) map[string]bool {
		res, err := s.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, tl := range res.Tools {
			out[tl.Name] = true
		}
		return out
	}
	if n := names(as); !n["list_tasks"] || n["apply_changes"] || n["plan_task_update"] || n["search_mail_extractions"] || n["read_mail"] {
		t.Fatalf("first OAuth session tools = %v", n)
	}
	if out, isErr := callText(t, ctx, as, "list_tasks", map[string]any{}); isErr || !strings.Contains(out, "OAuth MCP canary") {
		t.Fatalf("alice list_tasks = %v %s", isErr, out)
	}

	type row struct {
		ID         string     `json:"id"`
		Kind       string     `json:"kind"`
		ClientID   string     `json:"client_id"`
		AllowWrite bool       `json:"allow_write"`
		LastUsedAt *time.Time `json:"last_used_at"`
		RevokedAt  *time.Time `json:"revoked_at"`
	}
	var list struct {
		Items         []row  `json:"items"`
		OAuthClientID string `json:"oauth_client_id"`
	}
	alice.json("GET", "/api/mcp/tokens", nil, "", 200, &list)
	if len(list.Items) != 1 || list.Items[0].Kind != "oauth" || list.Items[0].ClientID != "lifeholder-mcp" ||
		list.Items[0].AllowWrite || list.Items[0].LastUsedAt == nil || list.OAuthClientID != "lifeholder-mcp" {
		t.Fatalf("alice's rows = %+v", list)
	}
	aliceRow := list.Items[0].ID

	// Bob signs in with the same client: his own row; Alice's list does not show it.
	bs, err := mcpSession(t, ctx, e.srv.URL, e.idp.mcpToken(t, "sub-boris"))
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()
	if out, isErr := callText(t, ctx, bs, "list_tasks", map[string]any{}); isErr || strings.Contains(out, "OAuth MCP canary") {
		t.Fatalf("bob sees alice's private task: %v %s", isErr, out)
	}
	bob.json("GET", "/api/mcp/tokens", nil, "", 200, &list)
	if len(list.Items) != 1 || list.Items[0].ID == aliceRow || list.Items[0].Kind != "oauth" {
		t.Fatalf("bob's rows = %+v", list)
	}
	bob.json("PATCH", "/api/mcp/tokens/"+aliceRow, strings.NewReader(`{"allow_write":true}`), "application/json", 404, nil)

	// Alice allows writes: the next request is served them, and a plan is bound to her row.
	alice.json("PATCH", "/api/mcp/tokens/"+aliceRow, strings.NewReader(`{"allow_write":true}`), "application/json", 200, nil)
	ws, err := mcpSession(t, ctx, e.srv.URL, e.idp.mcpToken(t, "sub-anna"))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	if n := names(ws); !n["apply_changes"] || !n["plan_task_update"] {
		t.Fatalf("allow_write not served: %v", n)
	}
	if n := names(bs); n["apply_changes"] {
		t.Fatal("alice's allow_write reached bob's row")
	}
	out, isErr := callText(t, ctx, ws, "plan_task_update", map[string]any{"items": []map[string]any{{"id": task.ID, "op": "done"}}})
	var wrapped struct {
		Result struct {
			ProposalID string `json:"proposal_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &wrapped); isErr || err != nil || wrapped.Result.ProposalID == "" {
		t.Fatalf("plan_task_update = %v %s", isErr, out)
	}
	var ref string
	if err := e.db.InScope(ctx, aliceScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT origin_ref FROM proposed_actions WHERE id = $1`, wrapped.Result.ProposalID).Scan(&ref)
	}); err != nil || ref != "mcp_token:"+aliceRow {
		t.Fatalf("plan origin_ref = %q, %v (want the OAuth row %s)", ref, err, aliceRow)
	}
	if out, isErr := callText(t, ctx, ws, "apply_changes", map[string]any{"proposal_ids": []string{wrapped.Result.ProposalID}}); isErr ||
		!strings.Contains(out, `"executed"`) {
		t.Fatalf("apply_changes = %v %s", isErr, out)
	}
	if out, isErr := callText(t, ctx, ws, "list_changes", map[string]any{}); isErr || !strings.Contains(out, wrapped.Result.ProposalID) {
		t.Fatalf("list_changes = %v %s", isErr, out)
	}

	// Alice blocks the client for herself: 403 (Bob unaffected); enabling lets it in again.
	alice.json("DELETE", "/api/mcp/tokens/"+aliceRow, nil, "", 204, nil)
	if resp := postMCP(t, e.srv.URL, e.idp.mcpToken(t, "sub-anna")); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("blocked: %d", resp.StatusCode)
	}
	if resp := postMCP(t, e.srv.URL, e.idp.mcpToken(t, "sub-boris")); resp.StatusCode != 200 {
		t.Fatalf("bob after alice's block: %d", resp.StatusCode)
	}
	alice.json("PATCH", "/api/mcp/tokens/"+aliceRow, strings.NewReader(`{"enabled":true}`), "application/json", 200, nil)
	if resp := postMCP(t, e.srv.URL, e.idp.mcpToken(t, "sub-anna")); resp.StatusCode != 200 {
		t.Fatalf("re-enabled: %d", resp.StatusCode)
	}

	// A personal token keeps working next to OAuth.
	var created struct {
		Secret string `json:"secret"`
	}
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Laptop"}`), "application/json", 201, &created)
	if resp := postMCP(t, e.srv.URL, created.Secret); resp.StatusCode != 200 {
		t.Fatalf("personal token with OAuth on: %d", resp.StatusCode)
	}
}
