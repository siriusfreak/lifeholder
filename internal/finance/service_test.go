package finance

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	// Each table gets a parent account / connection inserted by A first where it needs one.
	newAcct := func(tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		return insertAccount(ctx, tx, s, newAccount{source: AccountFile, visibility: v, name: "Giro", currency: "EUR"})
	}
	exists := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, id).Scan(&ok)
			return ok, err
		}
	}
	tests := []struct {
		table       string
		privateOnly bool
		insert      dbtest.InsertFunc
	}{
		{"accounts", false, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			return newAcct(tx, s, v)
		}},
		{"transactions", false, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			acct, err := newAcct(tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			a, err := getAccount(ctx, tx, acct, false)
			if err != nil {
				return uuid.Nil, err
			}
			r := raw("2026-11-02", "-12.30", "REWE", "Einkauf")
			id, _, err := insertTransaction(ctx, tx, a, nil, TxCSV, r, dedupeHashes(a.ID, []RawTransaction{r})[0], nil)
			return id, err
		}},
		// The values entered for an account on a day (ADR 0006 §5), a core table finance hosts.
		{"balance_statements", false, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			acct, err := newAcct(tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO balance_statements (owner_id, household_id, visibility, subject_kind, subject_id,
				on_date, amount, origin) VALUES ($1, $2, $3, 'account', $4, '2026-12-31', 100.00, 'entered') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), acct).Scan(&id)
			return id, err
		}},
		{"finance_rules", false, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			r, _, err := insertRule(ctx, tx, s, Rule{Visibility: v, Field: FieldMerchant, Op: OpEquals, Value: "rewe " + string(v),
				CategoryKey: "groceries.supermarket", Status: RuleActive})
			return r.ID, err
		}},
		{"finance_receipt_matches", false, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			if err := upsertMatchRow(ctx, tx, s, matchRow{ExtractionID: uuid.New(), Kind: "receipt", Visibility: v,
				Status: ReceiptUnmatched}, t0); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM finance_receipt_matches WHERE owner_id = $1 ORDER BY created_at DESC, id LIMIT 1`,
				s.UserID).Scan(&id)
			return id, err
		}},
		{"finance_merchants", true, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO finance_merchants (owner_id, household_id, visibility, key, name, category_key,
				source, confidence) VALUES ($1, $2, $3, 'rewe', 'REWE', 'groceries', 'user', 1) RETURNING id`,
				s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}},
		{"finance_imports", true, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			acct, err := newAcct(tx, s, scope.Private)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO finance_imports (owner_id, household_id, visibility, account_id, format,
				filename, sha256, imported, duplicates) VALUES ($1, $2, $3, $4, 'camt053', 'x.xml', $5, 0, 0) RETURNING id`,
				s.UserID, s.HouseholdID, string(v), acct, make([]byte, 32)).Scan(&id)
			return id, err
		}},
		{"bank_connections", true, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO bank_connections (owner_id, household_id, visibility, provider, aspsp_name,
				aspsp_country, session_sealed, valid_until) VALUES ($1, $2, $3, 'enablebanking', 'DKB', 'DE', 'v1:x', now())
				RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}},
		{"bank_link_attempts", true, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			hash := uuid.New()
			err := tx.QueryRow(ctx, `INSERT INTO bank_link_attempts (owner_id, household_id, visibility, provider, aspsp_name,
				aspsp_country, state_hash, valid_until) VALUES ($1, $2, $3, 'enablebanking', 'DKB', 'DE', $4, now()) RETURNING id`,
				s.UserID, s.HouseholdID, string(v), append(hash[:], hash[:]...)).Scan(&id)
			return id, err
		}},
		{"finance_category_changes", true, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			acct, err := newAcct(tx, s, scope.Private)
			if err != nil {
				return uuid.Nil, err
			}
			a, err := getAccount(ctx, tx, acct, false)
			if err != nil {
				return uuid.Nil, err
			}
			r := raw("2026-11-02", "-1.00", "X", "Y")
			txID, _, err := insertTransaction(ctx, tx, a, nil, TxCSV, r, dedupeHashes(a.ID, []RawTransaction{r})[0], nil)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO finance_category_changes (owner_id, household_id, visibility, transaction_id,
				previous_review, new_category) VALUES ($1, $2, $3, $4, false, 'other') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), txID).Scan(&id)
			return id, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			var opts []dbtest.IsolationOption
			if tc.privateOnly {
				opts = append(opts, dbtest.PrivateOnly())
			}
			dbtest.AssertIsolation(t, d, tc.insert, exists(tc.table), opts...)
		})
	}
}

func TestSharedAccountVisibleToSpouse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Private)
	mine := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, joint, raw("2026-11-03", "-1240.00", "Vermieter Hausverwaltung", "Miete 11/2026"))
	f.ingest(t, f.hh.A, mine, raw("2026-11-04", "-9.99", "Netflix", "Abo"))

	if got := f.txs(t, f.hh.B, TxFilter{}); len(got) != 0 {
		t.Fatalf("spouse sees %d private transactions", len(got))
	}
	// Sharing the joint account shares its transactions in the same step.
	share := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, f.hh.B, joint.ID, AccountPatch{Visibility: &share}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse may not share A's private account: %v", err)
	}
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, joint.ID, AccountPatch{Visibility: &share}); err != nil {
		t.Fatal(err)
	}
	got := f.txs(t, f.hh.B, TxFilter{})
	if len(got) != 1 || got[0].Counterparty != "Vermieter Hausverwaltung" || got[0].Visibility != scope.Household {
		t.Fatalf("spouse sees %+v", got)
	}
	accts, err := f.svc.ListAccounts(ctx, f.hh.B, ListAll)
	if err != nil || len(accts) != 1 || accts[0].ID != joint.ID || accts[0].TxCount != 1 {
		t.Fatalf("spouse accounts = %+v %v", accts, err)
	}
	if got := f.txs(t, f.hh.B, TxFilter{Scope: ListMine}); len(got) != 0 {
		t.Errorf("mine for spouse = %d", len(got))
	}
	if got := f.txs(t, f.hh.A, TxFilter{Scope: ListHousehold}); len(got) != 1 {
		t.Errorf("household for owner = %d", len(got))
	}

	// The spouse may categorise the shared transaction (co-owned exception) …
	res, _, err := f.svc.Categorize(ctx, f.hh.B, got[0].ID, CategoryChange{Category: "housing.rent"})
	if err != nil || res.CategoryKey != "housing.rent" || res.CategorySource != SourceUser {
		t.Fatalf("spouse categorise: %+v %v", res, err)
	}
	// … but nothing else about it.
	err = f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET amount = 1 WHERE id = $1`, got[0].ID)
		return err
	})
	if err == nil {
		t.Fatal("spouse changed the amount of a shared transaction")
	}
	// Spouse's event is published as the actor, household-visible.
	if kinds := f.eventKinds(t, f.hh.A, got[0].ID); !slices.Contains(kinds, KindTxCategorized) {
		t.Errorf("owner does not see the categorised event: %v", kinds)
	}
	// Unsharing takes the transactions back.
	private := scope.Private
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, joint.ID, AccountPatch{Visibility: &private}); err != nil {
		t.Fatal(err)
	}
	if got := f.txs(t, f.hh.B, TxFilter{}); len(got) != 0 {
		t.Fatalf("after unsharing the spouse sees %d", len(got))
	}
}

func TestImportDedupe(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	in := ImportInput{Filename: "umsatz.csv", Data: []byte(dkbCSV)}
	first, created, err := f.svc.Import(ctx, f.hh.A, in)
	if err != nil || !created {
		t.Fatalf("import: %v %v", created, err)
	}
	if first.Imported != 3 || first.Duplicates != 0 || first.Format != "csv:dkb" {
		t.Fatalf("first import = %+v", first)
	}
	// The very same file: the earlier import comes back, nothing is added.
	again, created, err := f.svc.Import(ctx, f.hh.A, in)
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("re-import = %+v %v %v", again, created, err)
	}
	// An overlapping export (one new row, the others known) adds only the new one.
	overlap, created, err := f.svc.Import(ctx, f.hh.A, ImportInput{Filename: "umsatz2.csv", Data: []byte(dkbCSVOverlap)})
	if err != nil || !created || overlap.Imported != 1 || overlap.Duplicates != 3 || overlap.AccountID != first.AccountID {
		t.Fatalf("overlap = %+v %v %v", overlap, created, err)
	}
	// A bank API delivery of the same booking (other id source, same facts) is a duplicate too.
	accts, _ := f.svc.ListAccounts(ctx, f.hh.A, ListMine)
	if len(accts) != 1 || accts[0].IBAN != "DE02120300000000202051" || accts[0].Balance == nil {
		t.Fatalf("accounts = %+v", accts)
	}
	api := raw("2026-11-18", "-54.12", "REWE Markt GmbH", "REWE SAGT DANKE 12345 Kartenzahlung")
	api.SourceTxID = "eb-1"
	if res := f.ingest(t, f.hh.A, accts[0], api); res.Imported != 0 || res.Duplicates != 1 {
		t.Fatalf("API copy of a file booking = %+v", res)
	}
	// Two identical real payments on one day both stay.
	coffee := raw("2026-11-19", "-3.50", "Cafe", "Kartenzahlung")
	if res := f.ingest(t, f.hh.A, accts[0], coffee, coffee); res.Imported != 2 {
		t.Fatalf("two coffees = %+v", res)
	}
	if res := f.ingest(t, f.hh.A, accts[0], coffee, coffee); res.Duplicates != 2 {
		t.Fatalf("same two coffees again = %+v", res)
	}
	if n := len(jobsOf[CategorizeArgs](f.jobs)); n == 0 {
		t.Error("no categorisation queued after an import")
	}
	ims, err := f.svc.ListImports(ctx, f.hh.A)
	if err != nil || len(ims) != 2 {
		t.Fatalf("imports = %+v %v", ims, err)
	}
	if ims, _ := f.svc.ListImports(ctx, f.hh.B); len(ims) != 0 {
		t.Errorf("spouse sees imports: %+v", ims)
	}
}

func TestCrossSourceDedupe(t *testing.T) {
	f := newFixture(t)
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Private)
	// A Commerzbank CSV: no counterparty IBAN, the purpose as the bank's Buchungstext.
	f.ingestFrom(t, f.hh.A, a, TxCSV, raw("2026-11-18", "-85.00", "", "Stadtwerke Musterstadt Abschlag Strom 11/2026"),
		raw("2026-11-18", "-10.00", "", "Kartenzahlung Baeckerei"))
	// The bank API then delivers the same bookings with IBAN and its own text, plus a second
	// 10 EUR payment that day the file did not have yet.
	api := func(amount, purpose, iban, id string) RawTransaction {
		r := raw("2026-11-18", amount, "x", purpose)
		r.CounterpartyIBAN, r.SourceTxID = iban, id
		return r
	}
	res := f.ingestFrom(t, f.hh.A, a, TxEnableBanking,
		api("-85.00", "Abschlag Strom 11/2026 Vertragskonto 4711", "DE89370400440532013000", "eb-1"),
		api("-10.00", "BAECKEREI SCHMIDT//BERLIN/DE", "", "eb-2"),
		api("-10.00", "KIOSK AM PARK//BERLIN/DE", "", "eb-3"))
	if res.Imported != 1 || res.Duplicates != 2 {
		t.Fatalf("API after file = %+v, want 1 new and 2 known", res)
	}
	// The next sync's overlap window brings all three again: nothing new.
	res = f.ingestFrom(t, f.hh.A, a, TxEnableBanking,
		api("-85.00", "Abschlag Strom 11/2026 Vertragskonto 4711", "DE89370400440532013000", "eb-1"),
		api("-10.00", "BAECKEREI SCHMIDT//BERLIN/DE", "", "eb-2"),
		api("-10.00", "KIOSK AM PARK//BERLIN/DE", "", "eb-3"))
	if res.Imported != 0 || res.Duplicates != 3 {
		t.Fatalf("second sync = %+v", res)
	}
	if got := f.txs(t, f.hh.A, TxFilter{}); len(got) != 3 {
		t.Fatalf("transactions = %d, want 3", len(got))
	}
}

func TestImportAccountResolution(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// N26 exports name no IBAN: the account must be given.
	if _, _, err := f.svc.Import(ctx, f.hh.A, ImportInput{Filename: "n26.csv", Data: []byte(n26CSV)}); !errors.Is(err, ErrNeedAccount) {
		t.Fatalf("n26 without account: %v", err)
	}
	other := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	im, created, err := f.svc.Import(ctx, f.hh.A, ImportInput{Filename: "n26.csv", Data: []byte(n26CSV), AccountID: &other.ID})
	if err != nil || !created || im.Imported != 2 {
		t.Fatalf("n26 into account: %+v %v", im, err)
	}
	// A file of another account into the wrong one is refused.
	if _, _, err := f.svc.Import(ctx, f.hh.A, ImportInput{Filename: "x.csv", Data: []byte(dkbCSV), AccountID: &other.ID}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("IBAN mismatch: %v", err)
	}
	// The spouse cannot import into A's account.
	if _, _, err := f.svc.Import(ctx, f.hh.B, ImportInput{Filename: "n26b.csv", Data: []byte(n26CSV + "\n"), AccountID: &other.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse import into A's account: %v", err)
	}
	// A joint account A shares is not duplicated when B imports its statement.
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	_ = joint
	if _, _, err := f.svc.Import(ctx, f.hh.B, ImportInput{Filename: "dkb.csv", Data: []byte(dkbCSV)}); !errors.Is(err, ErrSharedBySpouse) {
		t.Fatalf("spouse import of the shared joint account: %v", err)
	}
	if _, _, err := f.svc.Import(ctx, f.hh.A, ImportInput{Filename: "x.bin", Data: []byte("hello")}); !errors.Is(err, ErrUnknownFormat) {
		t.Fatalf("unknown format: %v", err)
	}
}

func TestCategorizeLearnsAndRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, a,
		raw("2026-11-10", "-129.99", "Malermeister Krüger", "RE 2026-311 Malerarbeiten Flur"),
		raw("2026-11-12", "-80.00", "Malermeister Krüger", "RE 2026-340 Tapete"))
	// The pipeline (no model) leaves the unknown painter for review.
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	review := f.txs(t, f.hh.A, TxFilter{Review: true})
	if len(review) != 2 || review[0].MerchantName != "Malermeister Krüger" {
		t.Fatalf("review = %+v", review)
	}
	tag := TagHandwerker35a
	got, rule, err := f.svc.Categorize(ctx, f.hh.A, review[0].ID, CategoryChange{Category: "housing.repairs", TaxTag: &tag})
	if err != nil || got.TaxTag != TagHandwerker35a || got.NeedsReview {
		t.Fatalf("categorise: %+v %v", got, err)
	}
	if rule == nil || rule.Status != RuleSuggested || rule.Field != FieldMerchant || rule.Value != "malermeister krueger" {
		t.Fatalf("suggested rule = %+v", rule)
	}
	// Accepting the suggestion categorises the other painter booking still in review.
	if _, err := f.svc.SetRuleStatus(ctx, f.hh.B, rule.ID, RuleActive); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse accepts A's private suggestion: %v", err)
	}
	if _, err := f.svc.SetRuleStatus(ctx, f.hh.A, rule.ID, RuleActive); err != nil {
		t.Fatal(err)
	}
	if left := f.txs(t, f.hh.A, TxFilter{Review: true}); len(left) != 0 {
		t.Fatalf("review after accepting = %+v", left)
	}
	all := f.txs(t, f.hh.A, TxFilter{Category: "housing"})
	if len(all) != 2 || all[1].CategorySource != SourceUserRule && all[0].CategorySource != SourceUserRule {
		t.Fatalf("by rule = %+v", all)
	}
	rules, err := f.svc.ListRules(ctx, f.hh.A)
	if err != nil || len(rules) != 1 || rules[0].Hits != 1 {
		t.Fatalf("rules = %+v %v", rules, err)
	}
	// The correction also taught the merchant: a new painter booking is categorised by merchant.
	f.ingest(t, f.hh.A, a, raw("2026-11-15", "-20.00", "Malermeister Krüger", "Material"))
	if err := f.svc.DeleteRule(ctx, f.hh.A, rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	newest := f.txs(t, f.hh.A, TxFilter{Limit: 1})[0]
	if newest.CategoryKey != "housing.repairs" || newest.CategorySource != SourceMerchant {
		t.Fatalf("learned merchant = %+v", newest)
	}
	// Rules validate their category.
	if _, err := f.svc.CreateRule(ctx, f.hh.A, Rule{Field: FieldPurpose, Op: OpContains, Value: "x", CategoryKey: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad category rule: %v", err)
	}
}

func TestSummaryAndTaxReader(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	joint := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	mine := f.account(t, f.hh.A, "DE89370400440532013000", scope.Private)
	f.ingest(t, f.hh.A, mine,
		raw("2026-11-15", "4120.00", "Arbeitgeber GmbH", "Gehalt 11/2026"),
		RawTransaction{BookingDate: day("2026-11-10"), Amount: decimal.RequireFromString("-1000.00"), Currency: "EUR",
			Counterparty: "Ich", CounterpartyIBAN: joint.IBAN, Purpose: "Umbuchung"})
	f.ingest(t, f.hh.A, joint,
		raw("2026-11-18", "-860.00", "Malermeister Krüger", "RE 2026-311"),
		raw("2026-11-18", "-54.12", "REWE Markt GmbH", "Kartenzahlung"),
		raw("2025-12-01", "-50.00", "Rotes Kreuz", "Spende"))
	if _, err := f.categorizer(nil, nil).Run(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	painter, _ := byCounterparty(f.txs(t, f.hh.A, TxFilter{}), "Malermeister Krüger")
	if _, _, err := f.svc.Categorize(ctx, f.hh.A, painter.ID, CategoryChange{Category: "housing.repairs"}); err != nil {
		t.Fatal(err)
	}
	sum, err := f.svc.Summary(ctx, f.hh.A, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if !sum.Income.Equal(decimal.RequireFromString("4120")) || !sum.Expenses.Equal(decimal.RequireFromString("-914.12")) {
		t.Fatalf("income %s expenses %s (the transfer must not count)", sum.Income, sum.Expenses)
	}
	if sum.Transactions != 4 || sum.TaxRelevant != 1 {
		t.Fatalf("summary = %+v", sum)
	}
	var spent decimal.Decimal
	for _, c := range sum.ByCategory {
		if !c.Amount.IsNegative() {
			t.Fatalf("by_category holds income: %+v", sum.ByCategory)
		}
		spent = spent.Add(c.Amount)
	}
	if !spent.Equal(sum.Expenses) {
		t.Fatalf("by_category sums to %s, expenses %s", spent, sum.Expenses)
	}
	// Filters narrow the totals like the list; the review count stays the whole queue.
	onlyMine, err := f.svc.Summary(ctx, f.hh.A, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{AccountID: &mine.ID})
	if err != nil || !onlyMine.Income.Equal(decimal.RequireFromString("4120")) || !onlyMine.Expenses.IsZero() ||
		onlyMine.Transactions != 2 || onlyMine.Review != sum.Review {
		t.Fatalf("account summary = %+v %v", onlyMine, err)
	}
	rewe, err := f.svc.Summary(ctx, f.hh.A, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{Query: "rewe"})
	if err != nil || !rewe.Income.IsZero() || !rewe.Expenses.Equal(decimal.RequireFromString("-54.12")) || rewe.Transactions != 1 ||
		len(rewe.ByCategory) != 1 {
		t.Fatalf("search summary = %+v %v", rewe, err)
	}
	repairs, err := f.svc.Summary(ctx, f.hh.A, ListAll, day("2026-11-01"), day("2026-11-30"),
		SummaryFilter{Category: "housing", TaxTag: "handwerker_35a"})
	if err != nil || !repairs.Expenses.Equal(decimal.RequireFromString("-860")) || repairs.Transactions != 1 || repairs.TaxRelevant != 1 {
		t.Fatalf("category+tag summary = %+v %v", repairs, err)
	}
	if _, err := f.svc.Summary(ctx, f.hh.A, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{TaxTag: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad tag: %v", err)
	}
	spouse, err := f.svc.Summary(ctx, f.hh.B, ListAll, day("2026-11-01"), day("2026-11-30"), SummaryFilter{})
	if err != nil || !spouse.Income.IsZero() || !spouse.Expenses.Equal(decimal.RequireFromString("-914.12")) {
		t.Fatalf("spouse summary = %+v %v", spouse, err)
	}

	r := NewTaxReader(f.db)
	items, err := r.ListTaxRelevant(ctx, f.hh.B, 2026)
	if err != nil || len(items) != 1 || items[0].TaxTag != "handwerker_35a" || !items[0].Shared || !items[0].Confirmed ||
		items[0].OwnerID != f.hh.A.UserID {
		t.Fatalf("tax relevant = %+v %v", items, err)
	}
	totals, err := r.Totals(ctx, f.hh.A, 2026, []string{"housing", "income.salary"})
	if err != nil || len(totals) != 2 {
		t.Fatalf("totals = %+v %v", totals, err)
	}
	for _, tt := range totals {
		switch tt.CategoryKey {
		case "housing":
			if !tt.Amount.Equal(decimal.RequireFromString("-860")) || !tt.Shared {
				t.Errorf("housing = %+v", tt)
			}
		case "income.salary":
			if !tt.Amount.Equal(decimal.RequireFromString("4120")) || tt.Shared || tt.OwnerID != f.hh.A.UserID {
				t.Errorf("salary = %+v", tt)
			}
		}
	}
	if don, _ := r.ListTaxRelevant(ctx, f.hh.A, 2025); len(don) != 1 || don[0].TaxTag != "spende" {
		t.Errorf("2025 donations = %+v", don)
	}
	if _, err := r.Totals(ctx, f.hh.A, 2026, []string{"nope"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown category: %v", err)
	}
}

func day(s string) time.Time {
	d, _ := time.Parse(time.DateOnly, s)
	return d
}

func TestAccountLifecycleAndPaging(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	f.ingest(t, f.hh.A, a, raw("2026-11-01", "-1.00", "A", "x"), raw("2026-11-02", "-2.00", "B", "y"),
		raw("2026-11-03", "-3.00", "C", "z"))
	// Paging is keyset by booking date: three pages of one, newest first.
	var seen []string
	cursor := ""
	for {
		page, err := f.svc.ListTransactions(ctx, f.hh.B, TxFilter{Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range page.Items {
			seen = append(seen, x.Counterparty)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if !slices.Equal(seen, []string{"C", "B", "A"}) {
		t.Fatalf("pages = %v", seen)
	}
	if _, err := f.svc.ListTransactions(ctx, f.hh.A, TxFilter{Cursor: "%%%"}); !errors.Is(err, ErrBadCursor) {
		t.Errorf("bad cursor: %v", err)
	}
	if _, err := f.svc.ListTransactions(ctx, f.hh.A, TxFilter{Category: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad category: %v", err)
	}
	got, err := f.svc.GetTransaction(ctx, f.hh.B, f.txs(t, f.hh.A, TxFilter{Limit: 1})[0].ID)
	if err != nil || got.Counterparty != "C" {
		t.Fatalf("get = %+v %v", got, err)
	}
	// The spouse sees the shared account but may not rename or delete it.
	name := "Gemeinschaftskonto"
	if _, err := f.svc.UpdateAccount(ctx, f.hh.B, a.ID, AccountPatch{Name: &name}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse rename: %v", err)
	}
	if err := f.svc.DeleteAccount(ctx, f.hh.B, a.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse delete: %v", err)
	}
	renamed, err := f.svc.UpdateAccount(ctx, f.hh.A, a.ID, AccountPatch{Name: &name})
	if err != nil || renamed.Name != name {
		t.Fatalf("rename = %+v %v", renamed, err)
	}
	empty := " "
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, a.ID, AccountPatch{Name: &empty}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty name: %v", err)
	}
	if err := f.svc.DeleteAccount(ctx, f.hh.A, a.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.txs(t, f.hh.A, TxFilter{}); len(got) != 0 {
		t.Errorf("transactions after delete = %d", len(got))
	}
	if kinds := f.eventKinds(t, f.hh.B, a.ID); !slices.Contains(kinds, KindAccountDeleted) {
		t.Errorf("spouse did not learn about the deletion: %v", kinds)
	}
}

// recordingDerived is a Derived that records the calls.
type recordingDerived struct {
	visibility map[uuid.UUID]scope.Visibility
	deleted    []uuid.UUID
}

func (r *recordingDerived) SetSubjectsVisibility(_ context.Context, _ pgx.Tx, kind string, ids []uuid.UUID, v scope.Visibility) error {
	if kind != SubjectTransaction {
		return fmt.Errorf("kind %q", kind)
	}
	for _, id := range ids {
		r.visibility[id] = v
	}
	return nil
}

func (r *recordingDerived) DeleteSubjects(_ context.Context, _ pgx.Tx, kind string, ids []uuid.UUID) error {
	if kind != SubjectTransaction {
		return fmt.Errorf("kind %q", kind)
	}
	r.deleted = append(r.deleted, ids...)
	return nil
}

func TestAccountSharingAndDeletionCarryDerivedRows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	derived := &recordingDerived{visibility: map[uuid.UUID]scope.Visibility{}}
	f.svc.cfg.Derived = []Derived{derived}
	a := f.account(t, f.hh.A, "DE02120300000000202051", scope.Household)
	other := f.account(t, f.hh.A, "DE89370400440532013000", scope.Household)
	f.ingest(t, f.hh.A, a, raw("2026-11-01", "-1.00", "A", "x"), raw("2026-11-02", "-2.00", "B", "y"))
	f.ingest(t, f.hh.A, other, raw("2026-11-03", "-3.00", "C", "z"))
	want := map[uuid.UUID]bool{}
	for _, x := range f.txs(t, f.hh.A, TxFilter{AccountID: &a.ID}) {
		want[x.ID] = true
	}
	if len(want) != 2 {
		t.Fatalf("transactions = %d", len(want))
	}

	private := scope.Private
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, a.ID, AccountPatch{Visibility: &private}); err != nil {
		t.Fatal(err)
	}
	if len(derived.visibility) != 2 {
		t.Fatalf("derived visibility = %v", derived.visibility)
	}
	for id, v := range derived.visibility {
		if !want[id] || v != scope.Private {
			t.Errorf("derived %s = %s", id, v)
		}
	}
	if err := f.svc.DeleteAccount(ctx, f.hh.A, a.ID); err != nil {
		t.Fatal(err)
	}
	if len(derived.deleted) != 2 || !want[derived.deleted[0]] || !want[derived.deleted[1]] {
		t.Errorf("derived deleted = %v", derived.deleted)
	}
}
