package server

import (
	"bytes"
	"mime/multipart"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1/taxv1connect"
	"github.com/siriusfreak/lifeholder/internal/search"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// e2eCAMT is a synthetic camt.053 statement for one account.
func e2eCAMT(iban, ref, creditor, purpose, amount string) []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02">
 <BkToCstmrStmt><GrpHdr><MsgId>` + ref + `</MsgId></GrpHdr><Stmt><Id>` + ref + `</Id>
  <Acct><Id><IBAN>` + iban + `</IBAN></Id><Ccy>EUR</Ccy></Acct>
  <Ntry>
   <Amt Ccy="EUR">` + amount + `</Amt><CdtDbtInd>DBIT</CdtDbtInd><Sts>BOOK</Sts>
   <BookgDt><Dt>2026-11-18</Dt></BookgDt><AcctSvcrRef>` + ref + `</AcctSvcrRef>
   <NtryDtls><TxDtls>
    <RltdPties><Cdtr><Nm>` + creditor + `</Nm></Cdtr></RltdPties>
    <RmtInf><Ustrd>` + purpose + `</Ustrd></RmtInf>
   </TxDtls></NtryDtls>
  </Ntry>
 </Stmt></BkToCstmrStmt>
</Document>`)
}

// upload posts a multipart form with one file and string fields.
func (c client) upload(path, filename string, data []byte, fields map[string]string, wantStatus int, out any) {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	_, _ = fw.Write(data)
	_ = mw.Close()
	c.json("POST", path, &body, mw.FormDataContentType(), wantStatus, out)
}

type idList struct {
	Items []struct {
		ID         string `json:"id"`
		Visibility string `json:"visibility"`
		IsMine     bool   `json:"is_mine"`
		Title      string `json:"title"`
		Name       string `json:"name"`
	} `json:"items"`
}

func (l idList) has(id string) bool {
	for _, x := range l.Items {
		if x.ID == id {
			return true
		}
	}
	return false
}

type searchHits struct {
	Items []struct {
		Ref struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"ref"`
	} `json:"items"`
}

func (h searchHits) has(kind, id string) bool {
	for _, x := range h.Items {
		if x.Ref.Kind == kind && x.Ref.ID == id {
			return true
		}
	}
	return false
}

// TestEndToEndModules runs the feature modules together in the composed binary. A links nothing
// external: they import a private and a shared bank statement and a Trade Republic export, create
// a rule that turns imported payments into tasks, and chat with the (fake) model. B sees the shared
// account and its payment, never A's private account, broker account, chat or any of A's mail.
func TestEndToEndModules(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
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

	// A rule: every imported payment becomes a task (auto-approved, internal action).
	var rule struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
	}
	alice.json("POST", "/api/pipelines/rules", strings.NewReader(`{"name":"Payment → task",
		"trigger_kind":"finance.transaction_imported","enabled":true,
		"steps":[{"action":"task.create","auto":true,"params":{"title":"Check payment",
		"source_kind":"=event.subject_kind","source_id":"=event.subject_id",
		"dedupe_key":"=\"tx:\" + event.subject_id"}}]}`), "application/json", 201, &rule)
	if !rule.Enabled {
		t.Fatalf("rule = %+v", rule)
	}
	var rules idList
	bob.json("GET", "/api/pipelines/rules", nil, "", 200, &rules)
	if rules.has(rule.ID) {
		t.Error("B sees A's private rule")
	}

	// Bank statements: a private account and a shared one.
	type imported struct {
		AccountID string `json:"account_id"`
		Imported  int    `json:"imported"`
	}
	var priv, shared imported
	alice.upload("/api/finance/imports", "privat.xml",
		e2eCAMT("DE02120300000000202051", "P-1", "Apotheke am Markt", "Rezept 4711", "23.45"),
		map[string]string{"visibility": "private"}, 201, &priv)
	alice.upload("/api/finance/imports", "gemeinsam.xml",
		e2eCAMT("DE12500105170648489890", "S-1", "Stadtwerke Musterstadt", "Abschlag Strom", "88.00"),
		map[string]string{"visibility": "household"}, 201, &shared)
	if priv.Imported != 1 || shared.Imported != 1 || priv.AccountID == shared.AccountID {
		t.Fatalf("imports = %+v %+v", priv, shared)
	}
	var accounts []struct {
		ID         string `json:"id"`
		Visibility string `json:"visibility"`
		IsMine     bool   `json:"is_mine"`
	}
	bob.json("GET", "/api/finance/accounts", nil, "", 200, &accounts)
	if len(accounts) != 1 || accounts[0].ID != shared.AccountID || accounts[0].IsMine || accounts[0].Visibility != "household" {
		t.Fatalf("B's accounts = %+v", accounts)
	}
	alice.json("GET", "/api/finance/accounts", nil, "", 200, &accounts)
	if len(accounts) != 2 {
		t.Fatalf("A's accounts = %+v", accounts)
	}
	var txs struct {
		Items []struct {
			ID        string `json:"id"`
			AccountID string `json:"account_id"`
		} `json:"items"`
	}
	bob.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	if len(txs.Items) != 1 || txs.Items[0].AccountID != shared.AccountID {
		t.Fatalf("B's transactions = %+v", txs)
	}
	sharedTx := txs.Items[0].ID
	alice.json("GET", "/api/finance/transactions", nil, "", 200, &txs)
	var privateTx string
	for _, x := range txs.Items {
		if x.AccountID == priv.AccountID {
			privateTx = x.ID
		}
	}
	if len(txs.Items) != 2 || privateTx == "" {
		t.Fatalf("A's transactions = %+v", txs)
	}
	if resp, _ := bob.do("GET", "/api/finance/transactions/"+privateTx, nil, ""); resp.StatusCode != 404 {
		t.Errorf("B reads A's private transaction = %d, want 404", resp.StatusCode)
	}

	// The rule ran for both imported payments (the events are A's) and made A's tasks.
	var tasks idList
	waitFor(t, "rule-made tasks", func() bool {
		alice.json("GET", "/api/tasks", nil, "", 200, &tasks)
		return len(tasks.Items) == 2
	})
	var bobTasks idList
	bob.json("GET", "/api/tasks", nil, "", 200, &bobTasks)
	for _, x := range tasks.Items {
		if bobTasks.has(x.ID) {
			t.Errorf("B sees A's private task %s", x.ID)
		}
	}

	// Search: the shared payment is findable by both, the private one only by A.
	var hits searchHits
	waitFor(t, "indexed transactions", func() bool {
		alice.json("GET", "/api/search?q=Apotheke", nil, "", 200, &hits)
		return hits.has("transaction", privateTx)
	})
	waitFor(t, "B finds the shared payment", func() bool {
		bob.json("GET", "/api/search?q=Stadtwerke", nil, "", 200, &hits)
		return hits.has("transaction", sharedTx)
	})
	bob.json("GET", "/api/search?q=Apotheke", nil, "", 200, &hits)
	if hits.has("transaction", privateTx) {
		t.Error("B finds A's private payment")
	}

	// Trade Republic export into A's private broker account.
	var broker struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/invest/accounts", strings.NewReader(`{"broker":"trade_republic","label":"TR","domestic":true}`),
		"application/json", 201, &broker)
	csv, err := os.ReadFile("../plugins/traderepublic/testdata/tr_export.csv")
	if err != nil {
		t.Fatal(err)
	}
	var trImport struct {
		Added  int    `json:"added"`
		Status string `json:"status"`
	}
	alice.upload("/api/invest/imports/tr-csv", "tr.csv", csv, map[string]string{"account_id": broker.ID}, 201, &trImport)
	if trImport.Added == 0 {
		t.Fatalf("TR import = %+v", trImport)
	}
	var positions idList
	alice.json("GET", "/api/invest/positions", nil, "", 200, &positions)
	if len(positions.Items) == 0 {
		t.Error("A has no positions after the TR import")
	}
	bob.json("GET", "/api/invest/positions", nil, "", 200, &positions)
	if len(positions.Items) != 0 {
		t.Errorf("B sees A's private positions: %+v", positions)
	}
	var brokers idList
	bob.json("GET", "/api/invest/accounts", nil, "", 200, &brokers)
	if brokers.has(broker.ID) {
		t.Error("B sees A's private broker account")
	}

	// Mail: A's mailbox holds one email (seeded as if synced); B can reach none of it.
	var emailID uuid.UUID
	if err := e.db.InScope(e.ctx, aliceScope, func(tx pgx.Tx) error {
		var acct uuid.UUID
		if err := tx.QueryRow(e.ctx, `INSERT INTO google_accounts (owner_id, household_id, google_sub, email, refresh_token_sealed)
			VALUES ($1, $2, 'g-anna', 'anna@gmail.test', 'sealed') RETURNING id`, aliceScope.UserID, aliceScope.HouseholdID).Scan(&acct); err != nil {
			return err
		}
		return tx.QueryRow(e.ctx, `INSERT INTO emails (owner_id, household_id, account_id, gmail_id, thread_id, internal_at,
				from_addr, subject, body_text, kind)
			VALUES ($1, $2, $3, 'abc1', 'abc1', now(), 'arzt@praxis.test', 'Befund Kündigungsbestätigung',
				'Ihr Befund liegt vor. Kündigungsbestätigung anbei.', 'personal') RETURNING id`,
			aliceScope.UserID, aliceScope.HouseholdID, acct).Scan(&emailID)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.river.Insert(e.ctx, search.IndexArgs{ScopedArgs: jobs.Scoped(aliceScope), SubjectKind: "email",
		SubjectID: emailID}, nil); err != nil {
		t.Fatal(err)
	}
	q := "/api/search?q=" + url.QueryEscape("Kündigungsbestätigung")
	waitFor(t, "A finds her email", func() bool {
		alice.json("GET", q, nil, "", 200, &hits)
		return hits.has("email", emailID.String())
	})
	bob.json("GET", q, nil, "", 200, &hits)
	if len(hits.Items) != 0 {
		t.Errorf("B's search reaches A's mail: %+v", hits)
	}
	var emails idList
	alice.json("GET", "/api/mail/emails?view=all", nil, "", 200, &emails)
	if !emails.has(emailID.String()) {
		t.Errorf("A's mail = %+v", emails)
	}
	bob.json("GET", "/api/mail/emails?view=all", nil, "", 200, &emails)
	if len(emails.Items) != 0 {
		t.Errorf("B lists A's mail: %+v", emails)
	}
	for _, p := range []string{"/api/mail/emails/" + emailID.String(), "/api/mail/emails/" + emailID.String() + "/html?images=1"} {
		if resp, _ := bob.do("GET", p, nil, ""); resp.StatusCode != 404 {
			t.Errorf("B GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	// The seeded row has no stored .eml, so no HTML: the frame's page answers 404 to its owner too.
	if resp, _ := alice.do("GET", "/api/mail/emails/"+emailID.String()+"/html", nil, ""); resp.StatusCode != 404 {
		t.Errorf("A GET html of a mail without one = %d, want 404", resp.StatusCode)
	}
	var account struct {
		Linked bool `json:"linked"`
	}
	bob.json("GET", "/api/google/account", nil, "", 200, &account)
	if account.Linked {
		t.Error("B sees A's Google link as theirs")
	}
	alice.json("GET", "/api/google/account", nil, "", 200, &account)
	if !account.Linked {
		t.Error("A's Google link is not shown to A")
	}

	// Chat with the fake model; B cannot read the conversation.
	var session struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/agent/sessions", strings.NewReader(`{}`), "application/json", 201, &session)
	resp, stream := alice.do("POST", "/api/agent/sessions/"+session.ID+"/messages",
		strings.NewReader(`{"content":"Сколько я потратил в аптеке?"}`), "application/json")
	if resp.StatusCode != 200 || !strings.Contains(string(stream), "event: done") {
		t.Fatalf("chat turn: %d %s", resp.StatusCode, stream)
	}
	var msgs struct {
		Items []struct {
			Role string `json:"role"`
		} `json:"items"`
	}
	alice.json("GET", "/api/agent/sessions/"+session.ID+"/messages", nil, "", 200, &msgs)
	if len(msgs.Items) != 2 || msgs.Items[0].Role != "user" || msgs.Items[1].Role != "assistant" {
		t.Fatalf("messages = %+v", msgs)
	}
	if resp, _ := bob.do("GET", "/api/agent/sessions/"+session.ID+"/messages", nil, ""); resp.StatusCode != 404 {
		t.Errorf("B reads A's chat = %d, want 404", resp.StatusCode)
	}
	var sessions idList
	bob.json("GET", "/api/agent/sessions", nil, "", 200, &sessions)
	if sessions.has(session.ID) {
		t.Error("B lists A's chat")
	}

	// Tax gathers its sources (payroll, calendar, invest, finance, documents, subscriptions) in A's scope.
	var overview map[string]any
	alice.taxRPC(taxv1connect.TaxServiceGetTaxOverviewProcedure, &taxv1.GetTaxOverviewRequest{}, &taxv1.GetTaxOverviewResponse{},
		"", map[string]any{"year": 2026}, 200, "overview", &overview)

	// Subscriptions: a manual one is private to its owner.
	var sub map[string]any
	alice.json("POST", "/api/subscriptions", strings.NewReader(`{"name":"Netflix","amount":"13.99","cadence":"monthly"}`),
		"application/json", 201, &sub)
	var subs struct {
		Items []map[string]any `json:"items"`
	}
	alice.json("GET", "/api/subscriptions", nil, "", 200, &subs)
	if len(subs.Items) != 1 || subs.Items[0]["category"] != "streaming" {
		t.Fatalf("alice's subscriptions %+v", subs)
	}
	bob.json("GET", "/api/subscriptions", nil, "", 200, &subs)
	if len(subs.Items) != 0 {
		t.Errorf("bob sees alice's private subscription")
	}
	var summary map[string]any
	alice.json("GET", "/api/subscriptions/summary", nil, "", 200, &summary)
	if summary["monthly"] != "13.99" {
		t.Errorf("summary %+v", summary)
	}

	// Forecast: computed from the other modules' ports in each caller's scope; B sees nothing of A's
	// private subscription.
	var fc struct {
		Items []map[string]any `json:"items"`
		Total []any            `json:"total"`
	}
	alice.json("GET", "/api/forecast?days=30", nil, "", 200, &fc)
	if len(fc.Total) != 31 {
		t.Errorf("alice's forecast %+v", fc)
	}
	bob.json("GET", "/api/forecast", nil, "", 200, &fc)
	for _, it := range fc.Items {
		if it["kind"] == "subscription" {
			t.Errorf("bob's forecast has a subscription %+v", it)
		}
	}
	var nw map[string]any
	alice.json("GET", "/api/forecast/networth", nil, "", 200, &nw)
}
