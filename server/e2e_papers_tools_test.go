package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// TestEndToEndPapersTools runs «Бумаги и дела»'s agent tools in the composed binary over /mcp:
// documents_list, cases_list and permits_deadlines answer each spouse with what that spouse's pages
// show (Boris never Anna's private document or case) inside the server's envelope; a write token's
// documents_plan_meta puts Anna's own document into her own case only after apply_changes, the case
// page then shows it and revert_change takes it out again; and from Anna's mail token (mail-tainted
// for good) a plan on the household's document waits for her in the app, refused to apply_changes
// and not in Boris's decisions.
func TestEndToEndPapersTools(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	type doc struct {
		ID string `json:"id"`
	}
	var priv, shared doc
	alice.upload("/api/documents", "Malerrechnung.pdf", []byte("%PDF-1.4\n% anna private\n%%EOF\n"),
		map[string]string{"visibility": "private"}, 201, &priv)
	alice.upload("/api/documents", "Mietvertrag.pdf", []byte("%PDF-1.4\n% anna shared\n%%EOF\n"),
		map[string]string{"visibility": "household"}, 201, &shared)
	type kase struct {
		ID       string `json:"id"`
		Timeline []struct {
			SubjectID *string `json:"subject_id"`
		} `json:"timeline"`
	}
	var own, hh kase
	alice.json("POST", "/api/cases", strings.NewReader(`{"title":"Renovierung Anna","kind":"general"}`), "application/json", 201, &own)
	alice.json("POST", "/api/cases", strings.NewReader(`{"title":"Umzug","kind":"move","visibility":"household"}`),
		"application/json", 201, &hh)

	type created struct {
		Secret string `json:"secret"`
	}
	var aRW, aMail, bRO created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude rw","allow_write":true}`), "application/json", 201, &aRW)
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Claude mail","allow_write":true,"allow_mail":true}`),
		"application/json", 201, &aMail)
	bob.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"Bob"}`), "application/json", 201, &bRO)
	as, err := mcpSession(t, ctx, e.srv.URL, aRW.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	ms, err := mcpSession(t, ctx, e.srv.URL, aMail.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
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
	aDocs, isErr := callText(t, ctx, as, "documents_list", map[string]any{})
	if isErr || !strings.Contains(aDocs, "document:"+priv.ID) || !strings.Contains(aDocs, "document:"+shared.ID) {
		t.Fatalf("Anna's documents_list = %v %s", isErr, aDocs)
	}
	read(aDocs)
	bDocs, isErr := callText(t, ctx, bs, "documents_list", map[string]any{})
	if isErr || strings.Contains(bDocs, priv.ID) || !strings.Contains(bDocs, shared.ID) {
		t.Fatalf("Boris's documents_list = %v %s", isErr, bDocs)
	}
	read(bDocs)
	bCases, isErr := callText(t, ctx, bs, "cases_list", map[string]any{})
	if isErr || strings.Contains(bCases, own.ID) || strings.Contains(bCases, "Renovierung") || !strings.Contains(bCases, hh.ID) {
		t.Fatalf("Boris's cases_list = %v %s", isErr, bCases)
	}
	read(bCases)
	if text, isErr := callText(t, ctx, bs, "cases_list", map[string]any{"case_ref": "case:" + own.ID}); !isErr {
		t.Fatalf("Boris read Anna's private case: %s", text)
	}
	for _, s := range []string{"Anna", "Boris"} {
		sess := as
		if s == "Boris" {
			sess = bs
		}
		text, isErr := callText(t, ctx, sess, "permits_deadlines", map[string]any{})
		if isErr {
			t.Fatalf("%s's permits_deadlines: %s", s, text)
		}
		read(text)
	}
	if res, err := bs.CallTool(ctx, &sdk.CallToolParams{Name: "documents_plan_meta", Arguments: map[string]any{"changes": []any{
		map[string]any{"document": "document:" + shared.ID, "type": "contract"}}}}); err == nil && !res.IsError {
		t.Fatal("a read-only token planned a document change")
	}

	// Anna's own document into her own case: a plan, applied by apply_changes, undone by revert_change.
	proposal := func(text string) string {
		var p struct {
			Result struct {
				ProposalID string `json:"proposal_id"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(text), &p); err != nil || p.Result.ProposalID == "" {
			t.Fatalf("plan = %s", text)
		}
		return p.Result.ProposalID
	}
	inCase := func(id string) bool {
		var k kase
		alice.json("GET", "/api/cases/"+own.ID, nil, "", 200, &k)
		for _, it := range k.Timeline {
			if it.SubjectID != nil && *it.SubjectID == id {
				return true
			}
		}
		return false
	}
	text, isErr := callText(t, ctx, as, "documents_plan_meta", map[string]any{"changes": []any{
		map[string]any{"document": "document:" + priv.ID, "type": "invoice", "link_cases": []any{"case:" + own.ID}}}})
	if isErr {
		t.Fatalf("documents_plan_meta: %s", text)
	}
	id := proposal(text)
	if inCase(priv.ID) {
		t.Fatal("the plan linked the case")
	}
	if text, isErr := callText(t, ctx, as, "apply_changes", map[string]any{"proposal_ids": []string{id}}); isErr {
		t.Fatalf("apply_changes: %s", text)
	}
	if !inCase(priv.ID) {
		t.Fatal("not in the case after apply")
	}
	if text, isErr := callText(t, ctx, as, "revert_change", map[string]any{"proposal_id": id}); isErr {
		t.Fatalf("revert_change: %s", text)
	}
	if inCase(priv.ID) {
		t.Fatal("still in the case after revert")
	}

	// The mail token: its plan on the household's document is Anna's to approve in the app, and
	// Boris does not see it.
	text, isErr = callText(t, ctx, ms, "documents_plan_meta", map[string]any{"changes": []any{
		map[string]any{"document": "document:" + shared.ID, "type": "contract"}}})
	if isErr {
		t.Fatalf("mail token's documents_plan_meta: %s", text)
	}
	mid := proposal(text)
	if text, _ := callText(t, ctx, ms, "apply_changes", map[string]any{"proposal_ids": []string{mid}}); !strings.Contains(text, "needs_approval") &&
		!strings.Contains(text, "refused") {
		t.Fatalf("apply_changes applied a mail-tainted plan on a shared document: %s", text)
	}
	var queue struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	connectJSON(t, bob, "/lifeholder.actions.v1.ActionsService/ListDecisions", &queue)
	for _, d := range queue.Items {
		if d.ID == mid {
			t.Fatal("Boris sees the mail-tainted plan")
		}
	}
	var mine struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	connectJSON(t, alice, "/lifeholder.actions.v1.ActionsService/ListDecisions", &mine)
	found := false
	for _, d := range mine.Items {
		found = found || d.ID == mid
	}
	if !found {
		t.Fatal("Anna does not see her mail-tainted plan to approve")
	}
}

// connectJSON calls a Connect procedure with an empty JSON request as c and reads its answer.
func connectJSON(t *testing.T, c client, path string, out any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, c.base+path, strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Origin", e2eOrigin)
	req.Header.Set(httpx.CSRFHeader, "1")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: %v: %s", path, err, b)
	}
}
