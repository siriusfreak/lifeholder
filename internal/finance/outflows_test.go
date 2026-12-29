package finance

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestSEPARefs(t *testing.T) {
	tests := []struct {
		purpose, cred, mref string
	}{
		{"EREF+123 MREF+M-2024-0042 CRED+DE98ZZZ09999999999 SVWZ+Beitrag Haftpflicht", "DE98ZZZ09999999999", "M-2024-0042"},
		{"Beitrag 01/26 Gläubiger-ID: DE98ZZZ09999999999, Mandatsreferenz: VN123456", "DE98ZZZ09999999999", "VN123456"},
		{"Glaeubiger-ID DE98ZZZ09999999999 Mandatsref. ABC/7", "DE98ZZZ09999999999", "ABC/7"},
		{"Lastschrift DE98ZZZ09999999999 Vertrag 4711", "DE98ZZZ09999999999", ""},
		// Wrong check digits: not a creditor id.
		{"CRED+DE97ZZZ09999999999", "", ""},
		{"MREF+NOTPROVIDED CRED+DE98ZZZ09999999999", "DE98ZZZ09999999999", ""},
		{"REWE SAGT DANKE 12345", "", ""},
	}
	for _, tc := range tests {
		c, m := SEPARefs(tc.purpose)
		if c != tc.cred || m != tc.mref {
			t.Errorf("%q = %q %q, want %q %q", tc.purpose, c, m, tc.cred, tc.mref)
		}
	}
	got := withSEPARefs(RawTransaction{Purpose: "MREF+X1 CRED+DE98ZZZ09999999999", MandateRef: "KEEP"})
	if got.CreditorID != "DE98ZZZ09999999999" || got.MandateRef != "KEEP" {
		t.Errorf("withSEPARefs = %+v", got)
	}
}

// The tax register reads outflows: own range scan, payments only by default, Klarna accounts
// marked, and a spouse's shared booking added by id.
func TestTaxOutflows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	own := f.account(t, A, "DE89370400440532013000", scope.Private)
	var klarna Account
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		id, err := insertAccount(ctx, tx, A, newAccount{source: AccountFile, visibility: scope.Private,
			iban: "DE02370400440054540402", name: "Klarna Konto", bankName: "Klarna Bank AB", currency: "EUR"})
		if err != nil {
			return err
		}
		klarna, err = getAccount(ctx, tx, id, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	spouseJoint := f.account(t, B, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, own, raw("2025-12-30", "-120.00", "Haftpflicht AG", "MREF+V-1 CRED+DE98ZZZ09999999999 SVWZ+Beitrag"),
		raw("2026-01-05", "15.00", "Haftpflicht AG", "Erstattung"), raw("2027-03-01", "-9.00", "Later", ""))
	f.ingest(t, A, klarna, raw("2026-02-01", "-59.90", "Thalia", "Bestellung 1"))
	f.ingest(t, B, spouseJoint, raw("2026-02-03", "-30.00", "MediaMarkt", ""), raw("2026-02-04", "-5.00", "Bäcker", ""))

	r := NewTaxReader(f.db)
	from, to := day("2025-01-01"), day("2026-12-31")
	got, err := r.Outflows(ctx, A, port.OutflowFilter{From: from, To: to, OwnOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("own payments in range = %+v", got)
	}
	ins, kl := got[0], got[1]
	if ins.CreditorID != "DE98ZZZ09999999999" || ins.MandateRef != "V-1" || ins.AccountKind != port.AccountBank ||
		!ins.Amount.IsNegative() || ins.Shared {
		t.Errorf("insurance debit = %+v", ins)
	}
	if kl.AccountKind != port.AccountKlarna || kl.Name != "Thalia" {
		t.Errorf("klarna row = %+v", kl)
	}
	withIn, err := r.Outflows(ctx, A, port.OutflowFilter{From: from, To: to, OwnOnly: true, WithInflows: true})
	if err != nil || len(withIn) != 3 {
		t.Fatalf("with inflows = %+v %v", withIn, err)
	}

	// The spouse's shared booking: absent from A's own scan, added by id, never twice.
	var media uuid.UUID
	for _, tx := range f.txs(t, B, TxFilter{}) {
		if tx.Counterparty == "MediaMarkt" {
			media = tx.ID
		}
	}
	both, err := r.Outflows(ctx, A, port.OutflowFilter{From: from, To: to, OwnOnly: true, IDs: []uuid.UUID{media, ins.ID}})
	if err != nil || len(both) != 3 {
		t.Fatalf("own + by id = %+v %v", both, err)
	}
	onlyIDs, err := r.Outflows(ctx, A, port.OutflowFilter{IDs: []uuid.UUID{media}})
	if err != nil || len(onlyIDs) != 1 || onlyIDs[0].ID != media || !onlyIDs[0].Shared || onlyIDs[0].OwnerID != B.UserID {
		t.Fatalf("by id only = %+v %v", onlyIDs, err)
	}
	// Without OwnOnly the visible shared bookings join the scan; B never sees A's private ones.
	all, err := r.Outflows(ctx, A, port.OutflowFilter{From: from, To: to})
	if err != nil || len(all) != 4 {
		t.Fatalf("all visible = %+v %v", all, err)
	}
	spouse, err := r.Outflows(ctx, B, port.OutflowFilter{IDs: []uuid.UUID{ins.ID}})
	if err != nil || len(spouse) != 0 {
		t.Fatalf("spouse read A's private booking: %+v %v", spouse, err)
	}

	// Stories: the refund nets against the premium (StoryAnchor), the anchor counts as it is; a
	// loan counts nowhere.
	var refund uuid.UUID
	for _, o := range withIn {
		if o.Amount.IsPositive() {
			refund = o.ID
		}
	}
	story := uuid.New()
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO finance_story_members (owner_id, household_id, tx_id, story_id, anchor_tx_id, net)
			VALUES ($1, $2, $3, $4, $3, 'own'), ($1, $2, $5, $4, $3, 'purchase'), ($1, $2, $6, $4, NULL, 'none')`,
			A.UserID, A.HouseholdID, ins.ID, story, refund, kl.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	nets, err := r.Outflows(ctx, A, port.OutflowFilter{From: from, To: to, OwnOnly: true, WithInflows: true})
	if err != nil || len(nets) != 3 {
		t.Fatalf("with stories = %+v %v", nets, err)
	}
	for _, o := range nets {
		switch o.ID {
		case ins.ID:
			if o.StoryNet != "" || o.StoryAnchor != uuid.Nil {
				t.Errorf("anchor = %+v", o)
			}
		case refund:
			if o.StoryNet != port.StoryNetPurchase || o.StoryAnchor != ins.ID {
				t.Errorf("refund = %+v", o)
			}
		case kl.ID:
			if o.StoryNet != port.StoryNetNone || o.StoryAnchor != uuid.Nil {
				t.Errorf("loan = %+v", o)
			}
		}
	}
	// The spouse sees nothing of A's private story.
	if b, err := r.Outflows(ctx, B, port.OutflowFilter{IDs: []uuid.UUID{refund}}); err != nil || len(b) != 0 {
		t.Errorf("spouse = %+v %v", b, err)
	}
}

// The matcher's verdicts reach tax for the caller's own extractions only (a private receipt's
// verdict is invisible to the spouse).
func TestTaxReceiptMatches(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := f.account(t, A, "DE02120300000000202051", scope.Household)
	f.ingest(t, A, joint, raw("2026-03-11", "-23.45", "REWE SAGT DANKE", ""))
	src := &fakePayables{}
	matched := src.add(payable(A, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10"))
	lone := src.add(payable(A, "receipt", "Buchhandlung", "99.00", "2026-03-10"))
	mustMatch(t, f.receipts(src, &fakeTasks{}), A)

	r := NewTaxReader(f.db)
	unknown := uuid.New()
	got, err := r.ReceiptMatches(ctx, A, []uuid.UUID{matched.ID, lone.ID, unknown})
	if err != nil {
		t.Fatal(err)
	}
	if got[matched.ID].Status != port.MatchMatched || got[lone.ID].Status != port.MatchUnmatched || got[lone.ID].Reason == "" {
		t.Errorf("verdicts = %+v", got)
	}
	if _, ok := got[unknown]; ok {
		t.Error("verdict for an unknown extraction")
	}
	if empty, err := r.ReceiptMatches(ctx, A, nil); err != nil || len(empty) != 0 {
		t.Errorf("no ids = %+v %v", empty, err)
	}
	spouse, err := r.ReceiptMatches(ctx, B, []uuid.UUID{matched.ID, lone.ID})
	if err != nil || len(spouse) != 0 {
		t.Errorf("spouse sees private verdicts: %+v %v", spouse, err)
	}
}

// The upkeep backfill fills creditor ids and mandates of existing rows from their purpose, once.
func TestFillSEPARefs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	own := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, own, raw("2026-01-02", "-10.00", "Versicherung", "x"))
	err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		// A row ingested before the mapping existed: the refs are only in the purpose.
		if _, err := tx.Exec(ctx, `UPDATE transactions SET purpose = 'MREF+V-9 CRED+DE98ZZZ09999999999', creditor_id = NULL,
			mandate_ref = NULL`); err != nil {
			return err
		}
		n, err := fillSEPARefs(ctx, tx)
		if err != nil || n != 1 {
			t.Errorf("first fill = %d %v", n, err)
		}
		if n, err = fillSEPARefs(ctx, tx); err != nil || n != 0 {
			t.Errorf("second fill = %d %v", n, err)
		}
		var cred, mref string
		if err := tx.QueryRow(ctx, `SELECT creditor_id, mandate_ref FROM transactions`).Scan(&cred, &mref); err != nil {
			return err
		}
		if cred != "DE98ZZZ09999999999" || mref != "V-9" {
			t.Errorf("filled = %q %q", cred, mref)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
