package server

import (
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode/qr"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestEndToEndGiroCode (§9.51): a scanned invoice with an EPC QR code gets an exact payable — the
// code's amount and reference, not what the (fake) model read — and the later bank debit naming the
// invoice number links to it automatically through the documents → finance matcher.
func TestEndToEndGiroCode(t *testing.T) {
	e := newE2E(t)
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	aliceScope := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}

	code, err := qr.Encode([]byte("BCD\n002\n1\nSCT\n\nElektro Schmidt GmbH\nDE89370400440532013000\nEUR412.37\n\n\nRE-2026-0815"),
		qr.LevelM, -1)
	if err != nil {
		t.Fatal(err)
	}
	scan := pdftest.Scan(t, pdftest.WithImage(pdftest.Letter(9, 18), code.Image(3, 4), 300, 520))
	var doc struct {
		ID string `json:"id"`
	}
	alice.upload("/api/documents", "rechnung-elektro.pdf", scan, nil, 201, &doc)

	type epcJSON struct {
		IBAN   string `json:"iban"`
		Amount string `json:"amount"`
		Text   string `json:"text"`
	}
	var got struct {
		Status string   `json:"status"`
		EPC    *epcJSON `json:"epc"`
	}
	waitFor(t, "invoice extracted with its GiroCode", func() bool {
		alice.json("GET", "/api/documents/"+doc.ID, nil, "", 200, &got)
		return got.Status == "extracted"
	})
	if got.EPC == nil || got.EPC.IBAN != "DE89370400440532013000" || got.EPC.Amount != "412.37" || got.EPC.Text != "RE-2026-0815" {
		t.Fatalf("epc = %+v", got.EPC)
	}

	// The fake model reads a fixed date; the real one reads the invoice date (two weeks before the debit).
	if err := e.db.InScope(e.ctx, aliceScope, func(tx pgx.Tx) error {
		_, err := tx.Exec(e.ctx, `UPDATE documents SET extracted = jsonb_set(extracted, '{date}', '"2026-11-04"') WHERE id = $1`, doc.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	alice.upload("/api/finance/imports", "konto.xml",
		e2eCAMT("DE12500105170648489890", "S-77", "Elektro Schmidt GmbH", "RE-2026-0815", "412.37"),
		map[string]string{"visibility": "private"}, 201, nil)
	if _, err := e.app.river.Insert(e.ctx, finance.MatchReceiptsArgs{ScopedArgs: jobs.Scoped(aliceScope)}, nil); err != nil {
		t.Fatal(err)
	}
	type receiptView struct {
		ID           string `json:"id"`
		Status       string `json:"status"`
		Transactions []struct {
			ID string `json:"id"`
		} `json:"transactions"`
	}
	var list struct {
		Items []receiptView `json:"items"`
	}
	waitFor(t, "invoice matched to the debit", func() bool {
		alice.json("GET", "/api/finance/receipts?scope=all", nil, "", 200, &list)
		for _, r := range list.Items {
			if r.ID == doc.ID && r.Status == "matched" && len(r.Transactions) == 1 {
				return true
			}
		}
		return false
	})
}
