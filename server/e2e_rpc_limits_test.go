package server

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1/exportv1connect"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1/mcpv1connect"
)

// The token and export RPCs take the bodies their REST routes take (4 KiB), not the general
// RPC limit: a larger message is refused before any handler reads it.
func TestTokenAndExportRPCBodyLimit(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	pad := `,"padding":"` + strings.Repeat("x", 5<<10) + `"`
	for _, proc := range []string{mcpv1connect.TokenServiceCreateMcpTokenProcedure, exportv1connect.ExportServiceCreateExportRunProcedure} {
		if code, body := agentRPC(t, alice, proc, `{"name":"x"`+pad+`}`); code != 429 {
			t.Errorf("%s with 5 KiB = %d %s", proc, code, body)
		}
	}
	// A small one still gets through to the handler.
	if code, body := agentRPC(t, alice, mcpv1connect.TokenServiceListMcpTokensProcedure, `{}`); code != 200 {
		t.Fatalf("list = %d %s", code, body)
	}
}
