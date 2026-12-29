package mcp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	mcpv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1/mcpv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/mcp/tokens and lifeholder.mcp.v1.TokenService (ARCH-V2 §7.2): Anna's
// three tokens (one with mail, one with write rights, one revoked) and Boris's one, through both
// APIs as each of them, the answers in the REST shape and refusals by their code. MCP connections
// are each person's own: Boris's answers hold none of Anna's tokens, and neither API lets him
// change or revoke one. A new token's secret differs per call and is shown once, in both answers.

func cop(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractTokens(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mailA, _, err := f.svc.Create(ctx, a, "Annas Laptop", Access{Mail: true})
	if err != nil {
		t.Fatal(err)
	}
	writeA, _, err := f.svc.Create(ctx, a, "Annas Agent", Access{Write: true})
	if err != nil {
		t.Fatal(err)
	}
	oldA, _, err := f.svc.Create(ctx, a, "Annas altes Tablet", Access{})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Revoke(ctx, a, oldA.ID); err != nil {
		t.Fatal(err)
	}
	tokB, _, err := f.svc.Create(ctx, b, "Boris Desktop", Access{})
	if err != nil {
		t.Fatal(err)
	}

	who := a
	rest := func() *Server { return NewServer(f.svc, testTools(t, &fakeProposals{}), testOps(t), testPolicy) }
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, rest(), discard) },
		func(s *rpc.Servers) { NewRPCServer(rest()).Register(s.Public) })
	list := cop("GET", "/api/mcp/tokens", "", mcpv1connect.TokenServiceListMcpTokensProcedure, &mcpv1.ListMcpTokensRequest{},
		&mcpv1.ListMcpTokensResponse{})

	got := rpctest.Same(t, h, "ListMcpTokens as Anna", list, rpctest.Shape{}).(map[string]any)
	if items := got["items"].([]any); len(items) != 3 {
		t.Errorf("Anna's tokens: %v", items)
	}
	who = b
	got = rpctest.Same(t, h, "ListMcpTokens as Boris", list, rpctest.Shape{}).(map[string]any)
	if items := got["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != tokB.ID.String() {
		t.Errorf("Boris's tokens: %v", items)
	}
	rpctest.Hidden(t, h, "ListMcpTokens as Boris", list, mailA.ID.String(), writeA.ID.String(), oldA.ID.String(),
		"Annas Laptop", "Annas Agent", "Annas altes Tablet")

	update := func(id uuid.UUID, body string, req *mcpv1.UpdateMcpTokenRequest) rpctest.Op {
		req.Id = id.String()
		return cop("PATCH", "/api/mcp/tokens/"+id.String(), body, mcpv1connect.TokenServiceUpdateMcpTokenProcedure, req,
			&mcpv1.UpdateMcpTokenResponse{})
	}
	revoke := func(id uuid.UUID) rpctest.Op {
		return cop("DELETE", "/api/mcp/tokens/"+id.String(), "", mcpv1connect.TokenServiceRevokeMcpTokenProcedure,
			&mcpv1.RevokeMcpTokenRequest{Id: id.String()}, &mcpv1.RevokeMcpTokenResponse{})
	}
	// Boris can neither change nor revoke Anna's token.
	rpctest.Fails(t, h, "UpdateMcpToken of Anna's as Boris", "not_found",
		update(mailA.ID, `{"allow_write":true}`, &mcpv1.UpdateMcpTokenRequest{AllowWrite: proto.Bool(true)}))
	rpctest.Fails(t, h, "RevokeMcpToken of Anna's as Boris", "not_found", revoke(mailA.ID))
	if toks, err := f.svc.List(ctx, a); err != nil || tokenByID(toks, mailA.ID).AllowWrite || tokenByID(toks, mailA.ID).RevokedAt != nil {
		t.Fatalf("Anna's token after Boris tried: %+v %v", tokenByID(toks, mailA.ID), err)
	}

	// Anna creates a token: each API answers with its own row and secret, the rest alike.
	who = a
	create := cop("POST", "/api/mcp/tokens", `{"name":"Annas Telefon","allow_mail":true,"allow_write":true}`,
		mcpv1connect.TokenServiceCreateMcpTokenProcedure,
		&mcpv1.CreateMcpTokenRequest{Name: "Annas Telefon", AllowMail: proto.Bool(true), AllowWrite: proto.Bool(true)},
		&mcpv1.CreateMcpTokenResponse{})
	created := rpctest.Same(t, h, "CreateMcpToken", create, rpctest.Shape{RPCFirst: true,
		Ignore: []string{"id", "hint", "secret", "created_at"}}).(map[string]any)
	rpcSecret := create.Resp.(*mcpv1.CreateMcpTokenResponse).GetSecret()
	restSecret, _ := created["secret"].(string)
	if !strings.HasPrefix(rpcSecret, TokenPrefix) || !strings.HasPrefix(restSecret, TokenPrefix) || rpcSecret == restSecret {
		t.Errorf("secrets: REST %q, RPC %q", restSecret, rpcSecret)
	}
	toks, err := f.svc.List(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, tk := range toks {
		if tk.Name == "Annas Telefon" {
			n++
			if !tk.AllowMail || !tk.AllowWrite || tk.RevokedAt != nil {
				t.Errorf("created token %+v", tk)
			}
		}
	}
	if n != 2 {
		t.Errorf("%d new tokens, want 2", n)
	}
	for _, s := range []string{rpcSecret, restSecret} {
		if p, err := f.svc.Authenticate(ctx, s); err != nil || p.Scope.UserID != a.UserID {
			t.Errorf("a new secret does not authenticate: %+v %v", p, err)
		}
	}
	rpctest.Fails(t, h, "CreateMcpToken without a name", "bad_request", cop("POST", "/api/mcp/tokens", `{"name":"  "}`,
		mcpv1connect.TokenServiceCreateMcpTokenProcedure, &mcpv1.CreateMcpTokenRequest{Name: "  "}, &mcpv1.CreateMcpTokenResponse{}))

	// Updates, RPC first: write rights on; a personal token's mail access is fixed.
	rpctest.Same(t, h, "UpdateMcpToken", update(mailA.ID, `{"allow_write":true}`,
		&mcpv1.UpdateMcpTokenRequest{AllowWrite: proto.Bool(true)}), rpctest.Shape{Wrap: "mcp_token", RPCFirst: true})
	if toks, _ := f.svc.List(ctx, a); !tokenByID(toks, mailA.ID).AllowWrite || !tokenByID(toks, mailA.ID).AllowMail {
		t.Errorf("updated token %+v", tokenByID(toks, mailA.ID))
	}
	rpctest.Fails(t, h, "UpdateMcpToken mail of a personal token", "bad_request",
		update(writeA.ID, `{"allow_mail":true}`, &mcpv1.UpdateMcpTokenRequest{AllowMail: proto.Bool(true)}))
	rpctest.Fails(t, h, "UpdateMcpToken nothing", "bad_request", update(writeA.ID, `{}`, &mcpv1.UpdateMcpTokenRequest{}))
	rpctest.Fails(t, h, "UpdateMcpToken revoked", "not_found",
		update(oldA.ID, `{"allow_write":true}`, &mcpv1.UpdateMcpTokenRequest{AllowWrite: proto.Bool(true)}))

	// Revoke through the RPC first: the token ends; REST repeating it is a no-op.
	rpctest.Same(t, h, "RevokeMcpToken", revoke(writeA.ID), rpctest.Shape{RPCFirst: true})
	if toks, _ := f.svc.List(ctx, a); tokenByID(toks, writeA.ID).RevokedAt == nil {
		t.Error("the revoked token is still live")
	}
	rpctest.Fails(t, h, "RevokeMcpToken unknown", "not_found", revoke(uuid.New()))

	// Boris's list still holds only his token.
	who = b
	rpctest.Hidden(t, h, "ListMcpTokens as Boris after", list, "Annas Telefon", rpcSecret, restSecret, mailA.ID.String())
}

func tokenByID(ts []Token, id uuid.UUID) Token {
	for _, t := range ts {
		if t.ID == id {
			return t
		}
	}
	return Token{}
}

// Scopes and mode through both APIs: a plan-only autonomous token is created alike, its mode
// changed alike, and Boris cannot change it.
func TestContractTokenScopes(t *testing.T) {
	f := newFixture(t)
	who := f.hh.A
	rest := func() *Server { return NewServer(f.svc, testTools(t, &fakeProposals{}), testOps(t), testPolicy) }
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, rest(), discard) },
		func(s *rpc.Servers) { NewRPCServer(rest()).Register(s.Public) })
	auto := mcpv1.McpTokenMode_MCP_TOKEN_MODE_AUTONOMOUS
	create := cop("POST", "/api/mcp/tokens", `{"name":"Claude Code · сервер","scopes":["records:plan"],"mode":"autonomous"}`,
		mcpv1connect.TokenServiceCreateMcpTokenProcedure,
		&mcpv1.CreateMcpTokenRequest{Name: "Claude Code · сервер", Scopes: []string{"records:plan"}, Mode: &auto},
		&mcpv1.CreateMcpTokenResponse{})
	got := rpctest.Same(t, h, "CreateMcpToken with scopes", create, rpctest.Shape{RPCFirst: true,
		Ignore: []string{"id", "hint", "secret", "created_at"}}).(map[string]any)
	tok := got["token"].(map[string]any)
	if tok["mode"] != "autonomous" || len(tok["scopes"].([]any)) != 2 || tok["allow_write"] != true {
		t.Fatalf("created = %v", tok)
	}
	id := create.Resp.(*mcpv1.CreateMcpTokenResponse).GetToken().GetId()
	inter := mcpv1.McpTokenMode_MCP_TOKEN_MODE_INTERACTIVE
	update := cop("PATCH", "/api/mcp/tokens/"+id, `{"mode":"interactive","scopes":["records:plan","records:apply"]}`,
		mcpv1connect.TokenServiceUpdateMcpTokenProcedure,
		&mcpv1.UpdateMcpTokenRequest{Id: id, Mode: &inter, Scopes: []string{"records:plan", "records:apply"}}, &mcpv1.UpdateMcpTokenResponse{})
	rpctest.Same(t, h, "UpdateMcpToken mode and scopes", update, rpctest.Shape{Wrap: "mcp_token", RPCFirst: true})
	if m := update.Resp.(*mcpv1.UpdateMcpTokenResponse).GetMcpToken(); m.GetMode() != inter || len(m.GetScopes()) != 3 {
		t.Fatalf("updated = %v", m)
	}
	rpctest.Fails(t, h, "unknown scope", "bad_request", cop("PATCH", "/api/mcp/tokens/"+id, `{"scopes":["admin"]}`,
		mcpv1connect.TokenServiceUpdateMcpTokenProcedure, &mcpv1.UpdateMcpTokenRequest{Id: id, Scopes: []string{"records:apply"},
			Mode: &auto}, &mcpv1.UpdateMcpTokenResponse{}))
	who = f.hh.B
	rpctest.Fails(t, h, "Boris changes Anna's mode", "not_found", cop("PATCH", "/api/mcp/tokens/"+id, `{"mode":"autonomous"}`,
		mcpv1connect.TokenServiceUpdateMcpTokenProcedure, &mcpv1.UpdateMcpTokenRequest{Id: id, Mode: &auto}, &mcpv1.UpdateMcpTokenResponse{}))
}
