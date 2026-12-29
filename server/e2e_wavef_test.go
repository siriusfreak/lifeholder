package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Wave f cross-wiring end to end over the real app: a phone capture's document upload retried with
// its Idempotency-Key stores one document (§9.59 × documents), and a bulk edit of bookings over the
// API is one «История» run whose id is the bulk run's, revertable from the history (§9.55 × §9.57).
func TestEndToEndWaveFCrossWiring(t *testing.T) {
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
	sa := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}

	// §9.59: the same capture sent twice (the first response was lost) is one document.
	upload := func() (*http.Response, docJSON) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("visibility", "private")
		fw, _ := mw.CreateFormFile("file", "bon.pdf")
		_, _ = fw.Write([]byte("%PDF-1.4\n% Kassenbon Späti\n%%EOF\n"))
		_ = mw.Close()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/documents", &body)
		req.Header.Set("Authorization", "Bearer "+alice.token)
		req.Header.Set("Origin", e2eOrigin)
		req.Header.Set(httpx.CSRFHeader, "1")
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set(httpx.IdempotencyHeader, "8f0c6a8e-3c1b-4a8e-9c55-1d2e3f4a5b6c.photo")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var d docJSON
		if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
			t.Fatal(err)
		}
		return resp, d
	}
	r1, d1 := upload()
	r2, d2 := upload()
	if r1.StatusCode != http.StatusCreated || r1.Header.Get(httpx.IdempotentReplayHeader) != "" {
		t.Fatalf("first upload %d %v", r1.StatusCode, r1.Header)
	}
	if r2.StatusCode != http.StatusCreated || r2.Header.Get(httpx.IdempotentReplayHeader) != "true" || d2.ID != d1.ID {
		t.Fatalf("retried upload %d %v: %s vs %s", r2.StatusCode, r2.Header, d2.ID, d1.ID)
	}

	// §9.55 × §9.57: two bookings, one bulk edit over the API.
	var ids []uuid.UUID
	if err := e.db.InScope(e.ctx, sa, func(tx pgx.Tx) error {
		var acct uuid.UUID
		if err := tx.QueryRow(e.ctx, `INSERT INTO accounts (owner_id, household_id, visibility, source, name, currency)
			VALUES ($1, $2, 'private', 'file', 'Giro', 'EUR') RETURNING id`, sa.UserID, sa.HouseholdID).Scan(&acct); err != nil {
			return err
		}
		rows, err := tx.Query(e.ctx, `INSERT INTO transactions (owner_id, household_id, visibility, account_id, booking_date,
			amount, currency, counterparty, source, dedupe_hash, category_key, category_source)
			SELECT $1, $2, 'private', $3, DATE '2026-10-01' + i, -20 - i, 'EUR', 'Hotel Lisboa', 'csv',
			       encode(sha256(('wavef-' || i)::bytea), 'hex'), 'travel.hotel', 'rule' FROM generate_series(1, 2) i RETURNING id`,
			sa.UserID, sa.HouseholdID, acct)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var bulk struct {
		RunID   string `json:"run_id"`
		Changed int    `json:"changed"`
	}
	alice.json("POST", "/api/finance/transactions/bulk", strings.NewReader(fmt.Sprintf(
		`{"ids":[%q,%q],"op":{"kind":"set_tax_tag","tax_tag":"werbungskosten"}}`, ids[0], ids[1])),
		"application/json", 200, &bulk)
	if bulk.Changed != 2 || bulk.RunID == "" {
		t.Fatalf("bulk = %+v", bulk)
	}
	var hist struct {
		Items []struct {
			Op        string `json:"op"`
			ActorKind string `json:"actor_kind"`
			RunID     string `json:"run_id"`
			RunLabel  string `json:"run_label"`
		} `json:"items"`
	}
	alice.json("GET", "/api/history/transactions/"+ids[0].String(), nil, "", 200, &hist)
	found := false
	for _, c := range hist.Items {
		if c.Op == "update" {
			found = true
			if c.RunID != bulk.RunID || c.ActorKind != "user" || c.RunLabel != "POST /api/finance/transactions/bulk" {
				t.Fatalf("history of the bulk edit = %+v, bulk run %s", c, bulk.RunID)
			}
		}
	}
	if !found {
		t.Fatalf("no update in the booking's history: %+v", hist.Items)
	}
	var rev struct {
		Reverted int `json:"reverted"`
	}
	alice.json("POST", "/api/history/runs/"+bulk.RunID+"/revert", nil, "", 200, &rev)
	if rev.Reverted != 2 {
		t.Fatalf("revert of the bulk run = %+v", rev)
	}
	var tags []string
	if err := e.db.InScope(e.ctx, sa, func(tx pgx.Tx) error {
		rows, err := tx.Query(e.ctx, `SELECT COALESCE(tax_tag, '') FROM transactions WHERE id = ANY($1) ORDER BY id`, ids)
		if err != nil {
			return err
		}
		tags, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(tags, ",") != "," {
		t.Fatalf("tax tags after the history revert = %v", tags)
	}
}
