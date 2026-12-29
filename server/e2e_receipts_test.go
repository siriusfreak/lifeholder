package server

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestEndToEndReceipts wires mail's reader into finance's matcher in the composed binary: A's
// private receipt from mail is matched to a booking on the shared account. A sees the match; B sees
// the booking but no receipt, no link and no count — until A shares the receipt.
func TestEndToEndReceipts(t *testing.T) {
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

	alice.upload("/api/finance/imports", "gemeinsam.xml",
		e2eCAMT("DE12500105170648489890", "S-1", "Stadtwerke Musterstadt", "Abschlag Strom", "88.00"),
		map[string]string{"visibility": "household"}, 201, nil)
	var receipt uuid.UUID
	if err := e.db.InScope(e.ctx, aliceScope, func(tx pgx.Tx) error {
		return tx.QueryRow(e.ctx, `INSERT INTO mail_extractions (owner_id, household_id, kind, merchant, total, currency, occurred_on)
			VALUES ($1, $2, 'invoice', 'Stadtwerke Musterstadt', 88.00, 'EUR', '2026-11-16') RETURNING id`,
			aliceScope.UserID, aliceScope.HouseholdID).Scan(&receipt)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.river.Insert(e.ctx, finance.MatchReceiptsArgs{ScopedArgs: jobs.Scoped(aliceScope)}, nil); err != nil {
		t.Fatal(err)
	}

	type txRef struct {
		ID string `json:"id"`
	}
	type receiptView struct {
		ID           string  `json:"id"`
		Status       string  `json:"status"`
		Transactions []txRef `json:"transactions"`
	}
	var list struct {
		Items  []receiptView  `json:"items"`
		Counts map[string]int `json:"counts"`
	}
	waitFor(t, "receipt matched", func() bool {
		alice.json("GET", "/api/finance/receipts?scope=all", nil, "", 200, &list)
		return len(list.Items) == 1 && list.Items[0].Status == "matched"
	})
	if len(list.Items[0].Transactions) != 1 {
		t.Fatalf("A's receipt = %+v", list.Items[0])
	}
	txID := list.Items[0].Transactions[0].ID

	var tx struct {
		ID           string `json:"id"`
		ReceiptCount int    `json:"receipt_count"`
		DisplayName  string `json:"display_name"`
	}
	alice.json("GET", "/api/finance/transactions/"+txID, nil, "", 200, &tx)
	if tx.ReceiptCount != 1 || tx.DisplayName != "Stadtwerke Musterstadt" {
		t.Fatalf("A's transaction = %+v", tx)
	}
	bob.json("GET", "/api/finance/transactions/"+txID, nil, "", 200, &tx)
	if tx.ReceiptCount != 0 {
		t.Fatalf("B counts A's private receipt: %+v", tx)
	}
	var linked []receiptView
	bob.json("GET", "/api/finance/transactions/"+txID+"/receipts", nil, "", 200, &linked)
	if len(linked) != 0 {
		t.Fatalf("B sees A's private receipt on the shared booking: %+v", linked)
	}
	bob.json("GET", "/api/finance/receipts", nil, "", 200, &list)
	if len(list.Items) != 0 || list.Counts["matched"] != 0 {
		t.Fatalf("B's receipts = %+v", list)
	}
	if resp, _ := bob.do("GET", "/api/finance/receipts/"+receipt.String(), nil, ""); resp.StatusCode != 404 {
		t.Fatalf("B reads A's receipt = %d", resp.StatusCode)
	}

	// A shares it through mail's use case: the verdict and the link follow.
	alice.json("PATCH", "/api/mail/extractions/"+receipt.String(), strings.NewReader(`{"visibility":"household"}`), "application/json", 200, nil)
	bob.json("GET", "/api/finance/transactions/"+txID+"/receipts", nil, "", 200, &linked)
	if len(linked) != 1 || linked[0].Status != "matched" {
		t.Fatalf("B after sharing = %+v", linked)
	}
}
