package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// settleCAMT is a camt.053 statement of one account with one booking to or from a named IBAN.
func settleCAMT(iban, ref, party, partyIBAN, amount, dir string, day time.Time) []byte {
	side, acct := "Cdtr", "CdtrAcct"
	if dir == "CRDT" {
		side, acct = "Dbtr", "DbtrAcct"
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<Document xmlns="urn:iso:std:iso:20022:tech:xsd:camt.053.001.02">
 <BkToCstmrStmt><GrpHdr><MsgId>` + ref + `</MsgId></GrpHdr><Stmt><Id>` + ref + `</Id>
  <Acct><Id><IBAN>` + iban + `</IBAN></Id><Ccy>EUR</Ccy></Acct>
  <Ntry>
   <Amt Ccy="EUR">` + amount + `</Amt><CdtDbtInd>` + dir + `</CdtDbtInd><Sts>BOOK</Sts>
   <BookgDt><Dt>` + day.Format(time.DateOnly) + `</Dt></BookgDt><AcctSvcrRef>` + ref + `</AcctSvcrRef>
   <NtryDtls><TxDtls>
    <RltdPties><` + side + `><Nm>` + party + `</Nm></` + side + `><` + acct + `><Id><IBAN>` + partyIBAN + `</IBAN></Id></` + acct + `></RltdPties>
    <RmtInf><Ustrd>Beleg ` + ref + `</Ustrd></RmtInf>
   </TxDtls></NtryDtls>
  </Ntry>
 </Stmt></BkToCstmrStmt>
</Document>`)
}

type settleJSON struct {
	Balance struct {
		Amount     string `json:"amount"`
		DebtorID   string `json:"debtor_id"`
		CreditorID string `json:"creditor_id"`
		Settled    bool   `json:"settled"`
	} `json:"balance"`
	Members []struct {
		ID        string     `json:"id"`
		CheckedAt *time.Time `json:"checked_at"`
	} `json:"members"`
	Months []struct {
		Total string `json:"total"`
	} `json:"months"`
}

// TestEndToEndSettle runs the settle-up in the composed binary with the real finance module (§9.54
// acceptance): A pays 1,000 € of household costs from a private account, the split is 60/40, B
// sees «B owes A 400 €» and nothing of A's private bookings; B's bank transfer to A's IBAN settles
// it. It also checks the Idempotency-Key middleware on the cash entry endpoint (§9.59).
func TestEndToEndSettle(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	bob := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-boris", "boris@example.test")}
	var me, bobMe struct {
		ID string `json:"id"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	bob.json("GET", "/api/identity/me", nil, "", 200, &bobMe)

	const ibanA, ibanB = "DE02120300000000202051", "DE75512108001245126199"
	now := time.Now().UTC()
	// In this month: a run publishes no month before the one the settings were made in (the
	// effective start), so a purchase three days ago (or the transfer below) fell out on the first
	// days of a month.
	paid := now.AddDate(0, 0, -3)
	if paid.Month() != now.Month() {
		paid = time.Date(now.Year(), now.Month(), 1, 12, 0, 0, 0, time.UTC)
	}
	start := time.Date(paid.Year(), paid.Month(), 1, 0, 0, 0, 0, time.UTC)
	type imported struct {
		AccountID string `json:"account_id"`
		Imported  int    `json:"imported"`
	}
	var priv, bobs imported
	alice.upload("/api/finance/imports", "anna.xml",
		settleCAMT(ibanA, "SA-1", "Möbelhaus Geheimname", "DE89370400440532013000", "1000.00", "DBIT", paid),
		map[string]string{"visibility": "private"}, 201, &priv)
	bob.upload("/api/finance/imports", "boris.xml",
		settleCAMT(ibanB, "SB-1", "Bäckerei", "DE44500105175407324931", "3.20", "DBIT", paid),
		map[string]string{"visibility": "private"}, 201, &bobs)
	if priv.Imported != 1 || bobs.Imported != 1 {
		t.Fatalf("imports %+v %+v", priv, bobs)
	}
	bob.json("PUT", "/api/settle/settings", strings.NewReader(fmt.Sprintf(
		`{"mode":"fixed","fixed_user_id":%q,"fixed_pct":"60","start_month":%q}`, me.ID, start.Format(time.DateOnly))),
		"application/json", 200, nil)

	// A counts the purchase as a household cost (whatever the categoriser made of it).
	var list struct {
		Items []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"items"`
	}
	month := "/api/settle/bookings?month=" + start.Format(time.DateOnly)
	alice.json("GET", month, nil, "", 200, &list)
	if len(list.Items) != 1 {
		t.Fatalf("A's bookings %+v", list)
	}
	secretTx := list.Items[0].ID
	alice.json("PUT", "/api/settle/bookings/"+secretTx+"/override", strings.NewReader(`{"mode":"include"}`),
		"application/json", 204, nil)

	var ov settleJSON
	alice.json("POST", "/api/settle/check", nil, "", 202, nil)
	waitFor(t, "A's run", func() bool {
		alice.json("GET", "/api/settle", nil, "", 200, &ov)
		return len(ov.Months) == 1 && ov.Months[0].Total == "1000.00"
	})
	bob.json("POST", "/api/settle/check", nil, "", 202, nil)
	waitFor(t, "B's run", func() bool {
		bob.json("GET", "/api/settle", nil, "", 200, &ov)
		for _, m := range ov.Members {
			if m.ID == bobMe.ID && m.CheckedAt != nil {
				return true
			}
		}
		return false
	})
	if ov.Balance.Amount != "400.00" || ov.Balance.DebtorID != bobMe.ID || ov.Balance.CreditorID != me.ID {
		t.Fatalf("B sees %+v", ov.Balance)
	}

	// B reads nothing of A's private booking through settle.
	_, raw := bob.do("GET", "/api/settle", nil, "")
	for _, leak := range []string{"Möbelhaus", "Geheimname", "SA-1", secretTx, priv.AccountID, ibanA} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("B's settle overview leaks %q", leak)
		}
	}
	bob.json("GET", month, nil, "", 200, &list)
	for _, x := range list.Items {
		if x.ID == secretTx || strings.Contains(x.Name, "Möbel") {
			t.Fatalf("B lists A's private booking: %+v", x)
		}
	}
	if resp, _ := bob.do("PUT", "/api/settle/bookings/"+secretTx+"/override", strings.NewReader(`{"mode":"exclude"}`),
		"application/json"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("B overrides A's booking: %d", resp.StatusCode)
	}

	// B pays A 400 € by bank transfer: B's run recognises A's IBAN and the balance is settled.
	bob.upload("/api/finance/imports", "boris-2.xml",
		settleCAMT(ibanB, "SB-2", "Anna", ibanA, "400.00", "DBIT", paid.Add(time.Hour)),
		map[string]string{"visibility": "private"}, 201, &bobs)
	bob.json("POST", "/api/settle/check", nil, "", 202, nil)
	waitFor(t, "the transfer settles the balance", func() bool {
		alice.json("GET", "/api/settle", nil, "", 200, &ov)
		return ov.Balance.Settled
	})

	// Idempotency-Key on a cash entry: the replay books once and says so.
	var wallet struct {
		ID string `json:"id"`
	}
	alice.json("POST", "/api/cash/wallets", strings.NewReader(`{"name":"Portemonnaie"}`), "application/json", 201, &wallet)
	post := func() *http.Response {
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/cash/entries", strings.NewReader(fmt.Sprintf(
			`{"wallet_id":%q,"amount":"4.20","category":"groceries","note":"Späti"}`, wallet.ID)))
		req.Header.Set("Authorization", "Bearer "+alice.token)
		req.Header.Set("Origin", e2eOrigin)
		req.Header.Set(httpx.CSRFHeader, "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpx.IdempotencyHeader, "outbox-entry-0001")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp
	}
	if r := post(); r.StatusCode != http.StatusCreated || r.Header.Get(httpx.IdempotentReplayHeader) != "" {
		t.Fatalf("first post %d %v", r.StatusCode, r.Header)
	}
	if r := post(); r.StatusCode != http.StatusCreated || r.Header.Get(httpx.IdempotentReplayHeader) != "true" {
		t.Fatalf("retry %d %v", r.StatusCode, r.Header)
	}
	var entries struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	alice.json("GET", "/api/cash/entries?wallet="+wallet.ID, nil, "", 200, &entries)
	if len(entries.Items) != 1 {
		t.Fatalf("cash entries after a retried post: %d", len(entries.Items))
	}

	// Without a service worker the share target's POST lands on the server: it sends the person to
	// /capture instead of a 405.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noRedirect.Post(e.srv.URL+captureSharePath, "multipart/form-data; boundary=x", strings.NewReader("--x--"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/capture?shared=lost" {
		t.Fatalf("share fallback %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
}
