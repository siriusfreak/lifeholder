package finance

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Audit 2026-11 (subscriptions/money #1, #3, #4, #8). Synthetic merchants and amounts.

func TestWalletDescriptorMerchant(t *testing.T) {
	for _, tc := range []struct{ cp, key string }{
		{"PAYPAL *SHOPNAME", "shopname"},
		{"PAYPAL *FOOBAR*P4A1B2C3", "foobar"},
		{"PayPal *Kino Palast 123", "kino palast"},
		{"KLARNA * ESIMSHOP", "esimshop"},
		{"PayPal Europe S.a.r.l. et Cie S.C.A", "paypal"},
		{"PAYPAL *", "paypal"},
	} {
		if m, ok := normalizeMerchant(tc.cp, ""); !ok || m.Key != tc.key {
			t.Errorf("normalizeMerchant(%q) = %+v %v, want %s", tc.cp, m, ok, tc.key)
		}
	}
}

// A learned category of an intermediary is ignored unless a person taught it; model transfers are
// transfers.
func TestIntermediaryLearningIgnored(t *testing.T) {
	c := candidate{Amount: decimal.RequireFromString("-9.99"), Merchant: Merchant{Key: "paypal", Name: "PayPal"}, HasMerchant: true}
	learned := map[string]learnedMerchant{"paypal": {Category: "subscriptions.streaming", Source: "llm", Confidence: 0.95}}
	if d, ok := merchantRule(c, learned); ok {
		t.Errorf("llm-learned intermediary applied: %+v", d)
	}
	learned["paypal"] = learnedMerchant{Category: "shopping", Source: "user", Confidence: 1}
	if d, ok := merchantRule(c, learned); !ok || d.Category != "shopping" {
		t.Errorf("user-taught intermediary: %+v %v", d, ok)
	}
	if d, ok := vote([]neighbour{{"transfers.internal", 0.97}, {"transfers.internal", 0.96}}, 0.9, 0.75); !ok || !d.Transfer {
		t.Errorf("knn transfer = %+v", d)
	}
	// Money to people and back stays spending until a story nets it (review R1).
	if d, ok := vote([]neighbour{{catP2P, 0.97}, {catP2P, 0.96}}, 0.9, 0.75); !ok || d.Transfer {
		t.Errorf("knn people = %+v", d)
	}
	learned["sparkasse"] = learnedMerchant{Category: catP2P, Source: "llm", Confidence: 0.9}
	if d, ok := merchantRule(candidate{Merchant: Merchant{Key: "sparkasse"}, HasMerchant: true}, learned); !ok || d.Transfer {
		t.Errorf("learned people = %+v %v", d, ok)
	}
	if !guessedTransfer("transfers.internal") || !guessedTransfer("transfers.duplicate") || guessedTransfer(catP2P) || guessedTransfer("shopping") {
		t.Error("guessedTransfer")
	}
}

func TestWalletMerchantRepairAndTransferBackfill(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a,
		raw("2026-11-01", "-12.00", "PAYPAL *SUPERMARKT", "card"),
		raw("2026-11-02", "-30.00", "PAYPAL *KINOCENTER", "card"),
		raw("2026-11-03", "-21.99", "PAYPAL *STREAMCO*P4A1B2C3", "card"),
		raw("2026-11-04", "-500.00", "Erika Beispiel", "Umbuchung"),
		raw("2026-11-05", "-7.00", "PAYPAL *BUCHLADEN", "card"),
		raw("2026-11-06", "-40.00", "Max Muster", "Rueckzahlung"))
	byCP := func() map[string]Transaction {
		out := map[string]Transaction{}
		for _, tx := range f.txs(t, f.hh.A, TxFilter{}) {
			out[tx.Counterparty] = tx
		}
		return out
	}
	// The state older versions left: every PayPal booking under «paypal», learned by the model as
	// streaming and filed by the merchant step; one a person categorised; a kNN transfer that is
	// no transfer.
	ids := byCP()
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET merchant_key = 'paypal', merchant_name = 'PayPal',
			category_key = 'subscriptions.streaming', category_source = 'merchant', category_confidence = 0.9
			WHERE counterparty LIKE 'PAYPAL%'`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'shopping', category_source = 'user' WHERE id = $1`,
			ids["PAYPAL *BUCHLADEN"].ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'transfers.internal', category_source = 'knn',
			category_confidence = 0.95, is_transfer = false WHERE id = $1`, ids["Erika Beispiel"].ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'transfers.people', category_source = 'llm',
			category_confidence = 0.9, is_transfer = false WHERE id = $1`, ids["Max Muster"].ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO finance_merchants (owner_id, household_id, key, name, category_key, source, confidence)
			VALUES ($1, $2, 'paypal', 'PayPal', 'subscriptions.streaming', 'llm', 0.9)`, f.hh.A.UserID, f.hh.A.HouseholdID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	run := func() (int, int) {
		var n, m int
		if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
			var err error
			if n, err = repairWalletMerchants(ctx, tx); err != nil {
				return err
			}
			m, err = flagModelTransfers(ctx, tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n, m
	}
	if n, m := run(); n == 0 || m != 1 {
		t.Fatalf("first run: %d repaired, %d transfers", n, m)
	}
	got := byCP()
	if s := got["PAYPAL *SUPERMARKT"]; s.MerchantKey != "supermarkt" || s.CategorySource != "" || s.CategoryKey != "" {
		t.Errorf("supermarket = %+v", s)
	}
	if s := got["PAYPAL *STREAMCO*P4A1B2C3"]; s.MerchantKey != "streamco" {
		t.Errorf("descriptor with reference = %+v", s)
	}
	if s := got["PAYPAL *BUCHLADEN"]; s.CategoryKey != "shopping" || s.CategorySource != SourceUser {
		t.Errorf("the person's category changed: %+v", s)
	}
	if s := got["Erika Beispiel"]; !s.IsTransfer {
		t.Errorf("knn transfer not flagged: %+v", s)
	}
	if s := got["Max Muster"]; s.IsTransfer {
		t.Errorf("people transfer flagged: %+v", s)
	}
	var learned int
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_merchants WHERE key = 'paypal'`).Scan(&learned)
	}); err != nil || learned != 0 {
		t.Fatalf("intermediary still learned: %d %v", learned, err)
	}
	// Idempotent.
	if n, m := run(); n != 0 || m != 0 {
		t.Errorf("second run changed %d / %d", n, m)
	}
	// The pipeline never learns an intermediary again.
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if err := learnMerchant(ctx, tx, f.hh.A, Merchant{Key: "paypal", Name: "PayPal"}, "shopping", "llm", 0.9); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM finance_merchants WHERE key = 'paypal'`).Scan(&learned)
	}); err != nil || learned != 0 {
		t.Fatalf("learned again: %d %v", learned, err)
	}
}

// A merchant learned after its bookings were queued categorises the queued ones on the next run;
// the guess's confidence and model stay with a queued row.
func TestRequeueAppliesLearnedMerchant(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a, raw("2026-10-14", "-12.00", "Stadtbibliothek Berlin", "Jahresgebühr"),
		raw("2026-11-14", "-14.00", "Stadtbibliothek Berlin", "Jahresgebühr"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	for _, tx := range f.txs(t, f.hh.A, TxFilter{}) {
		if !tx.NeedsReview {
			t.Fatalf("not queued: %+v", tx)
		}
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return learnMerchant(ctx, tx, f.hh.A, Merchant{Key: "stadtbibliothek berlin", Name: "Stadtbibliothek Berlin"},
			"education.books", "llm", 0.9)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	for _, tx := range f.txs(t, f.hh.A, TxFilter{}) {
		if tx.NeedsReview || tx.CategoryKey != "education.books" || tx.CategorySource != SourceMerchant {
			t.Errorf("queued row not re-evaluated: %+v", tx)
		}
	}
	// markReview keeps the guess's confidence and model.
	b := f.txs(t, f.hh.A, TxFilter{})[0]
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET category_key = NULL, category_source = NULL, needs_review = false
			WHERE id = $1`, b.ID); err != nil {
			return err
		}
		if err := markReview(ctx, tx, b.ID, decision{Category: "shopping", Confidence: 0.6, Model: "m/x"}, t0); err != nil {
			return err
		}
		var conf float64
		var model string
		if err := tx.QueryRow(ctx, `SELECT category_confidence::float8, category_model FROM transactions WHERE id = $1`, b.ID).
			Scan(&conf, &model); err != nil {
			return err
		}
		if conf != 0.6 || model != "m/x" {
			t.Errorf("guess = %v %q", conf, model)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A refund a story nets against its purchase asks for no category of its own: it leaves the review
// queue and its count.
func TestQueueSkipsStoryRefunds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a, raw("2026-11-01", "-80.00", "Schuhladen", "Kauf"),
		raw("2026-11-09", "80.00", "Schuhladen", "Erstattung"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	ids := map[string]Transaction{}
	for _, tx := range f.txs(t, f.hh.A, TxFilter{}) {
		ids[tx.Purpose] = tx
	}
	count := func() (int, int64) {
		q, err := f.svc.CategoryReview(ctx, f.hh.A, ListAll, false)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, g := range q.Groups {
			n += g.Count
		}
		s, err := f.svc.Summary(ctx, f.hh.A, ListAll, t0.AddDate(0, -1, 0), t0, SummaryFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return n, s.Review
	}
	if n, r := count(); n != 2 || r != 2 {
		t.Fatalf("before the story: queue %d, count %d", n, r)
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO finance_story_members (owner_id, household_id, tx_id, story_id, anchor_tx_id, net)
			VALUES ($1, $2, $3, gen_random_uuid(), $4, 'purchase')`,
			f.hh.A.UserID, f.hh.A.HouseholdID, ids["Erstattung"].ID, ids["Kauf"].ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n, r := count(); n != 1 || r != 1 {
		t.Errorf("after the story: queue %d, count %d", n, r)
	}
}
