package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestEndToEndHiddenBooking runs «Скрыть от …» (ARCHITECTURE.md §9.99) in the composed binary:
// Anna hides one booking of a shared account; Boris then finds it nowhere — not in the REST and RPC
// lists, not by id, not in search, not through his MCP token's read tools — while Anna still reads it
// everywhere, and «Показать снова» gives it back to him.
func TestEndToEndHiddenBooking(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	alice.json("GET", "/api/identity/me", nil, "", 200, nil)
	bob.json("GET", "/api/identity/me", nil, "", 200, nil)

	const iban = "DE02120300000000202051"
	day := time.Now().UTC().AddDate(0, 0, -2)
	shared := map[string]string{"visibility": "household"}
	alice.upload("/api/finance/imports", "a1.xml",
		settleCAMT(iban, "HB-1", "Juwelier Geheimname", "DE89370400440532013000", "300.00", "DBIT", day), shared, 201, nil)
	alice.upload("/api/finance/imports", "a2.xml",
		settleCAMT(iban, "HB-2", "Stadtwerke Sichtbar", "DE44500105175407324931", "80.00", "DBIT", day), shared, 201, nil)
	var txs struct {
		Items []struct {
			ID           string `json:"id"`
			Counterparty string `json:"counterparty"`
		} `json:"items"`
	}
	alice.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	var secret, visible string
	for _, x := range txs.Items {
		switch x.Counterparty {
		case "Juwelier Geheimname":
			secret = x.ID
		case "Stadtwerke Sichtbar":
			visible = x.ID
		}
	}
	if secret == "" || visible == "" {
		t.Fatalf("A's bookings %+v", txs)
	}
	var hits searchHits
	waitFor(t, "B finds the shared booking", func() bool {
		bob.json("GET", "/api/search?q=Geheimname", nil, "", 200, &hits)
		return hits.has("transaction", secret)
	})

	type created struct {
		Secret string `json:"secret"`
	}
	var aTok, bTok created
	alice.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"A"}`), "application/json", 201, &aTok)
	bob.json("POST", "/api/mcp/tokens", strings.NewReader(`{"name":"B"}`), "application/json", 201, &bTok)
	as, err := mcpSession(t, ctx, e.srv.URL, aTok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer as.Close()
	bs, err := mcpSession(t, ctx, e.srv.URL, bTok.Secret)
	if err != nil {
		t.Fatal(err)
	}
	defer bs.Close()

	// Boris cannot hide Anna's booking.
	if code, _ := agentRPC(t, bob, "/lifeholder.finance.v1.TransactionService/SetTransactionHidden",
		`{"id":"`+secret+`","hidden":true}`); code == 200 {
		t.Fatal("B hid A's booking")
	}
	code, b := agentRPC(t, alice, "/lifeholder.finance.v1.TransactionService/SetTransactionHidden",
		`{"id":"`+secret+`","hidden":true}`)
	var hid struct {
		Transaction struct {
			HiddenBy string `json:"hidden_by"`
		} `json:"transaction"`
	}
	if code != 200 || json.Unmarshal(b, &hid) != nil || hid.Transaction.HiddenBy != "HIDDEN_BY_USER" {
		t.Fatalf("hide: %d %s", code, b)
	}

	leaks := func(where string, body []byte) {
		t.Helper()
		for _, leak := range []string{secret, "Geheimname", "Juwelier"} {
			if strings.Contains(string(body), leak) {
				t.Errorf("B's %s shows the hidden booking (%q)", where, leak)
			}
		}
	}
	_, list := bob.do("GET", "/api/finance/transactions", nil, "")
	leaks("REST list", list)
	if !strings.Contains(string(list), visible) {
		t.Error("B lost the other shared booking")
	}
	if resp, _ := bob.do("GET", "/api/finance/transactions/"+secret, nil, ""); resp.StatusCode != 404 {
		t.Errorf("B reads the hidden booking by id: %d", resp.StatusCode)
	}
	_, rpcList := agentRPC(t, bob, "/lifeholder.finance.v1.TransactionService/ListTransactions", `{}`)
	leaks("RPC list", rpcList)
	_, summary := bob.do("GET", "/api/finance/summary", nil, "")
	if strings.Contains(string(summary), "380") {
		t.Errorf("B's summary still counts the hidden amount: %s", summary)
	}
	_, search := bob.do("GET", "/api/search?q=Geheimname", nil, "")
	leaks("search", search)
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"query_transactions", map[string]any{"text": "Geheimname", "whose": "all"}},
		{"query_transactions", map[string]any{"whose": "all", "group_by": "category"}},
		{"search_records", map[string]any{"query": "Juwelier Geheimname"}},
	} {
		out, _ := callText(t, ctx, bs, call.tool, call.args)
		leaks("MCP "+call.tool, []byte(out))
	}
	// Anna still has it, marked.
	if out, _ := callText(t, ctx, as, "query_transactions", map[string]any{"text": "Geheimname", "whose": "all"}); !strings.Contains(out, "Geheimname") {
		t.Errorf("A's MCP lost her hidden booking: %s", out)
	}
	alice.json("GET", "/api/finance/transactions/"+secret, nil, "", 200, nil)

	// «Показать снова».
	if code, b := agentRPC(t, alice, "/lifeholder.finance.v1.TransactionService/SetTransactionHidden",
		`{"id":"`+secret+`","hidden":false}`); code != 200 {
		t.Fatalf("show: %d %s", code, b)
	}
	bob.json("GET", "/api/finance/transactions/"+secret, nil, "", 200, nil)
	waitFor(t, "B finds the booking again", func() bool {
		bob.json("GET", "/api/search?q=Geheimname", nil, "", 200, &hits)
		return hits.has("transaction", secret)
	})
}
