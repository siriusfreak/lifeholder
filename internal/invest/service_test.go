package invest

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var ctx = context.Background()

// isolationCase inserts one row of a table (and whatever it references) as A.
type isolationCase struct {
	table  string
	insert func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error)
	opts   []dbtest.IsolationOption
}

func insertAccountRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO broker_accounts (owner_id, household_id, visibility, broker, account_ref, label, domestic)
		VALUES ($1, $2, $3, 'other', $4, 'Depot', true) RETURNING id`, s.UserID, s.HouseholdID, string(v), uuid.NewString()[:8]).Scan(&id)
	return id, err
}

func insertInstrumentRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	var id uuid.UUID
	isin := fmt.Sprintf("XS%09d0", rand.IntN(1_000_000_000))
	err := tx.QueryRow(ctx, `INSERT INTO instruments (owner_id, household_id, visibility, isin, name)
		VALUES ($1, $2, $3, $4, 'Bond') RETURNING id`, s.UserID, s.HouseholdID, string(v), isin).Scan(&id)
	return id, err
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	withAccount := func(q string) func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			acct, err := insertAccountRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			inst, err := insertInstrumentRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, q, s.UserID, s.HouseholdID, string(v), acct, inst).Scan(&id)
			return id, err
		}
	}
	cases := []isolationCase{
		{table: "broker_accounts", insert: insertAccountRow},
		{table: "instruments", insert: insertInstrumentRow},
		{table: "instrument_prices", insert: withAccount(`INSERT INTO instrument_prices (owner_id, household_id, visibility, instrument_id, as_of, price_eur, source)
			SELECT $1, $2, $3, $5, now()::date - (random() * 1000)::int, 1, 'manual' WHERE $4::uuid IS NOT NULL RETURNING id`)},
		{table: "broker_imports", insert: withAccount(`INSERT INTO broker_imports (owner_id, household_id, visibility, account_id, source)
			SELECT $1, $2, $3, $4, 'tr_csv' WHERE $5::uuid IS NOT NULL RETURNING id`)},
		{table: "broker_events", insert: withAccount(`INSERT INTO broker_events (owner_id, household_id, visibility, account_id, instrument_id,
			kind, trade_date, quantity, currency, amount, amount_eur, source, source_id)
			VALUES ($1, $2, $3, $4, $5, 'buy', '2026-01-02', 1, 'EUR', -10, -10, 'manual', gen_random_uuid()::text) RETURNING id`)},
		{table: "positions", insert: withAccount(`INSERT INTO positions (owner_id, household_id, visibility, account_id, instrument_id, quantity, cost_eur)
			VALUES ($1, $2, $3, $4, $5, 1, 10) RETURNING id`)},
		{table: "broker_tax_statements", insert: withAccount(`INSERT INTO broker_tax_statements (owner_id, household_id, visibility, account_id, year, capital_income)
			SELECT $1, $2, $3, $4, 2025, 10 WHERE $5::uuid IS NOT NULL RETURNING id`)},
		{table: "exemption_orders", insert: withAccount(`INSERT INTO exemption_orders (owner_id, household_id, visibility, account_id, year, amount)
			SELECT $1, $2, $3, $4, 2026, 500 WHERE $5::uuid IS NOT NULL RETURNING id`)},
		{table: "broker_transfer_lots", insert: withAccount(`WITH ev AS (INSERT INTO broker_events (owner_id, household_id,
			visibility, account_id, instrument_id, kind, trade_date, quantity, currency, amount, amount_eur, source, source_id)
			VALUES ($1, $2, $3, $4, $5, 'transfer_in', '2026-01-02', 1, 'EUR', 10, 10, 'manual', gen_random_uuid()::text) RETURNING id)
			INSERT INTO broker_transfer_lots (owner_id, household_id, visibility, account_id, event_id, position, acquired_on, quantity, cost_eur)
			SELECT $1, $2, $3, $4, ev.id, 0, '2020-01-02', 1, 10 FROM ev RETURNING id`)},
		{table: "ibkr_connections", opts: []dbtest.IsolationOption{dbtest.PrivateOnly()},
			insert: func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
				id := uuid.New()
				_, err := tx.Exec(ctx, `INSERT INTO ibkr_connections (id, owner_id, household_id, visibility, token_sealed, query_id)
					VALUES ($1, $2, $3, $4, 'v1:k:x:y', '1')`, id, s.UserID, s.HouseholdID, string(v))
				return id, err
			}},
	}
	for _, tc := range cases {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
				var n int
				err := tx.QueryRow(ctx, `SELECT count(*) FROM `+tc.table+` WHERE id = $1`, id).Scan(&n)
				return n == 1, err
			}, tc.opts...)
		})
	}
}

func TestImportTRCSV(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	data := readFixture(t, "tr_export.batch.json")
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: data})
	if err != nil {
		t.Fatal(err)
	}
	if im.Status != ImportDone || im.Added != 4 || im.Skipped != 2 || im.Duplicates != 0 || im.AccountID == nil {
		t.Fatalf("first import = %+v", im)
	}
	again, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: data})
	if err != nil || again.Added != 0 || again.Duplicates != 4 || *again.AccountID != *im.AccountID {
		t.Fatalf("re-import = %+v %v", again, err)
	}
	kinds := f.eventKinds(t, a)
	if count(kinds, KindEventsImported) != 1 || count(kinds, KindPositionChanged) != 2 || count(kinds, KindImportFinished) != 2 ||
		count(kinds, KindAccountUpdated) != 1 {
		t.Errorf("events = %v", kinds)
	}

	ps, err := f.svc.Positions(ctx, a, ListAll, nil)
	if err != nil || len(ps) != 2 {
		t.Fatalf("positions = %+v %v", ps, err)
	}
	byISIN := map[string]Position{}
	for _, p := range ps {
		byISIN[p.Instrument.ISIN] = p
	}
	eqDec(t, "stock qty", byISIN["US0378331005"].Quantity, "20")
	eqDec(t, "stock cost", byISIN["US0378331005"].CostEUR, "2000.5")
	eqDec(t, "etf qty", byISIN["IE00BK5BQT80"].Quantity, "4.5")

	rep, err := f.svc.Income(ctx, a, ListAll, 2026)
	if err != nil || len(rep.Accounts) != 1 {
		t.Fatalf("income = %+v %v", rep, err)
	}
	inc := rep.Accounts[0].Income
	eqDec(t, "stock losses", inc.Lines.StockLosses, "201.5") // 1799 − 20 × 100.025
	eqDec(t, "withheld", inc.Withheld.Total, "2.27")
	if !inc.Domestic || len(inc.Lines.Funds) != 1 || inc.Lines.Funds[0].Category != port.SonstigerFonds ||
		!slices.Contains(inc.Warnings, "unclassified_fund:IE00BK5BQT80") || len(inc.Evidence) != 4 {
		t.Errorf("income = %+v", inc)
	}

	// Classifying the ETF moves its distribution to Aktienfonds (30 % Teilfreistellung).
	etf := byISIN["IE00BK5BQT80"].Instrument
	if _, err := f.svc.ClassifyInstrument(ctx, a, etf.ID, InstrumentETF, port.Aktienfonds); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ClassifyInstrument(ctx, a, etf.ID, InstrumentStock, port.Aktienfonds); !errors.Is(err, ErrInvalid) {
		t.Errorf("stock with fund category: %v", err)
	}
	if _, err := f.svc.ClassifyInstrument(ctx, f.hh.B, etf.ID, InstrumentETF, port.Mischfonds); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse classified a private instrument: %v", err)
	}
	ci, err := f.svc.CapitalIncome(ctx, a, 2026)
	if err != nil || len(ci.Accounts) != 1 {
		t.Fatalf("capital income = %+v %v", ci, err)
	}
	funds := ci.Accounts[0].Lines.Funds
	if len(funds) != 1 || funds[0].Category != port.Aktienfonds {
		t.Fatalf("funds after classification = %+v", funds)
	}
	eqDec(t, "taxable distribution", funds[0].TaxableAfterExemption, "8.68") // 12.40 × 0.7

	// Freistellungsauftrag: used is the broker's taxable income up to the order (estimate).
	if err := f.svc.SetExemption(ctx, a, *im.AccountID, 2026, d("801"), false); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetExemption(ctx, a, *im.AccountID, 2026, d("1500"), false); !errors.Is(err, ErrInvalid) {
		t.Errorf("single order above 1000: %v", err)
	}
	ci, _ = f.svc.CapitalIncome(ctx, a, 2026)
	if got := ci.Accounts[0]; !got.ExemptionOrder.Equal(d("801")) || !got.ExemptionUsed.Equal(d("8.68")) || !got.ExemptionUsedEstimated {
		t.Errorf("exemption = %s used %s est %v", got.ExemptionOrder, got.ExemptionUsed, got.ExemptionUsedEstimated)
	}

	sum, err := f.svc.Summary(ctx, a, ListAll, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if len(sum.StockLosses) != 1 || !sum.StockLosses[0].Amount.Equal(d("201.5")) || !sum.ExemptionAllowance.Equal(d("1000")) {
		t.Errorf("summary = %+v", sum)
	}
	eqDec(t, "dividends kpi", sum.DividendsEUR, "12.4")

	page, err := f.svc.Events(ctx, a, EventFilter{Limit: 3})
	if err != nil || len(page.Items) != 3 || page.NextCursor == "" || page.Items[0].Kind != KindSell {
		t.Fatalf("events page = %+v %v", page, err)
	}
	next, err := f.svc.Events(ctx, a, EventFilter{Limit: 3, Cursor: page.NextCursor})
	if err != nil || len(next.Items) != 1 || next.Items[0].Kind != KindBuy || next.NextCursor != "" {
		t.Fatalf("second page = %+v %v", next, err)
	}
}

func TestSharingAccount(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "x.csv", Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	acct := *im.AccountID
	visibleToB := func() (int, int) {
		ps, err := f.svc.Positions(ctx, b, ListAll, nil)
		if err != nil {
			t.Fatal(err)
		}
		page, err := f.svc.Events(ctx, b, EventFilter{})
		if err != nil {
			t.Fatal(err)
		}
		return len(ps), len(page.Items)
	}
	if p, e := visibleToB(); p != 0 || e != 0 {
		t.Fatalf("spouse sees private broker data: %d positions, %d events", p, e)
	}
	if _, err := f.svc.UpdateAccount(ctx, b, acct, AccountPatch{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse update of a private account: %v", err)
	}
	shared := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, a, acct, AccountPatch{Visibility: &shared}); err != nil {
		t.Fatal(err)
	}
	if p, e := visibleToB(); p != 2 || e != 4 {
		t.Fatalf("after sharing the spouse sees %d positions, %d events", p, e)
	}
	ps, _ := f.svc.Positions(ctx, b, ListAll, nil)
	if ps[0].Instrument.Name == "" || ps[0].OwnerID != a.UserID {
		t.Errorf("shared position = %+v", ps[0])
	}
	if p, _ := f.svc.Positions(ctx, b, ListMine, nil); len(p) != 0 {
		t.Error("'mine' shows the spouse's positions")
	}
	if p, _ := f.svc.Positions(ctx, a, ListHousehold, nil); len(p) != 2 {
		t.Error("'household' misses shared positions")
	}
	if _, err := f.svc.UpdateAccount(ctx, b, acct, AccountPatch{Visibility: new(scope.Private)}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse unshare: %v", err)
	}
	if _, err := f.svc.ImportTRCSV(ctx, b, ImportFile{AccountID: &acct, Data: readFixture(t, "tr_export.batch.json")}); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse import into a shared account: %v", err)
	}
	ci, err := f.svc.CapitalIncome(ctx, b, 2026)
	if err != nil || len(ci.Accounts) != 1 || ci.Accounts[0].OwnerID != a.UserID {
		t.Fatalf("spouse capital income = %+v %v", ci, err)
	}
	if _, err := f.svc.UpdateAccount(ctx, a, acct, AccountPatch{Visibility: new(scope.Private)}); err != nil {
		t.Fatal(err)
	}
	if p, e := visibleToB(); p != 0 || e != 0 {
		t.Fatalf("after unsharing the spouse still sees %d positions, %d events", p, e)
	}
	var instVisible int
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM instruments`).Scan(&instVisible)
	}); err != nil || instVisible != 0 {
		t.Errorf("instruments still visible to the spouse: %d %v", instVisible, err)
	}
}

func TestIBKRConnectAndSync(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	const token = "123456789012345678901234"
	if _, err := f.svc.SetIBKR(ctx, a, "short", "1"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad token: %v", err)
	}
	c, err := f.svc.SetIBKR(ctx, a, token, "987654")
	if err != nil || c.Status != IBKRActive || c.QueryID != "987654" {
		t.Fatalf("connect = %+v %v", c, err)
	}
	var sealed string
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT token_sealed FROM ibkr_connections`).Scan(&sealed)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed, token) || !strings.HasPrefix(sealed, "v1:k1:") {
		t.Fatalf("token stored unsealed: %q", sealed)
	}
	if _, err := f.svc.IBKR(ctx, f.hh.B); !errors.Is(err, ErrNoIBKR) {
		t.Errorf("spouse sees the connection: %v", err)
	}
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	if len(syncs) != 1 || syncs[0].ConnectionID != c.ID || syncs[0].ImportID == uuid.Nil {
		t.Fatalf("queued syncs = %+v", syncs)
	}
	// Replacing the token keeps the row id the token is sealed to.
	c2, err := f.svc.SetIBKR(ctx, a, token+"9", "987654")
	if err != nil || c2.ID != c.ID {
		t.Fatalf("reconnect = %+v %v", c2, err)
	}

	f.flex.body = flexFixture(t, "activity")
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, syncs[0], nil); err != nil {
		t.Fatal(err)
	}
	if f.flex.token != token+"9" || f.flex.qid != "987654" {
		t.Errorf("fetched with %q/%q", f.flex.token, f.flex.qid)
	}
	ims, err := f.svc.Imports(ctx, a, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	var run Import
	for _, im := range ims {
		if im.ID == syncs[0].ImportID {
			run = im
		}
	}
	if run.Status != ImportDone || run.Added != 7 || run.AccountID == nil {
		t.Fatalf("run = %+v", run)
	}
	accts, _ := f.svc.ListAccounts(ctx, a, ListAll)
	if len(accts) != 1 || accts[0].Broker != BrokerIBKR || accts[0].AccountRef != "U1234567" || accts[0].Domestic {
		t.Fatalf("accounts = %+v", accts)
	}
	ps, _ := f.svc.Positions(ctx, a, ListAll, nil)
	if len(ps) != 2 {
		t.Fatalf("positions = %+v", ps)
	}
	for _, p := range ps {
		if p.PriceSource != "mark" {
			t.Errorf("%s valued by %q", p.Instrument.ISIN, p.PriceSource)
		}
	}
	rep, _ := f.svc.Income(ctx, a, ListAll, 2026)
	l := rep.Accounts[0].Income.Lines
	// Sold 5 of 10 AAPL: proceeds 1012 − 0.92 fee; cost 5 × (1800 + 0.90) / 10 = 900.45.
	eqDec(t, "stock gains", l.StockGains, "110.63")
	eqDec(t, "dividends", l.Dividends, "2.3")
	eqDec(t, "foreign tax", l.ForeignTaxPaid, "0.35")
	eqDec(t, "creditable", l.ForeignTaxCreditable, "0.35") // min(0.35, 15 % of 2.30)
}

func TestIBKRSyncFailures(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		attempts   int
		wantKind   river.EventKind
		wantStatus IBKRStatus
		wantCode   string
		wantRun    ImportStatus
	}{
		{"token expired", &FlexError{Code: "1012"}, 5, river.EventKindJobCancelled, IBKRNeedsToken, "token_invalid", ImportFailed},
		{"query invalid", &FlexError{Code: "1014"}, 5, river.EventKindJobCancelled, IBKRError, "query_invalid", ImportFailed},
		{"pending, retried", ErrFlexPending, 5, "", IBKRActive, "", ImportRunning},
		{"pending, last attempt", ErrFlexPending, 1, river.EventKindJobFailed, IBKRActive, "statement_pending", ImportFailed},
		{"other flex error, last attempt", &FlexError{Op: "GetStatement", Code: "1017", Message: "Reference code is invalid."},
			1, river.EventKindJobFailed, IBKRError, "ibkr_unavailable", ImportFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			a := f.hh.A
			c, err := f.svc.SetIBKR(ctx, a, "123456789012345678901234", "1")
			if err != nil {
				t.Fatal(err)
			}
			args := jobsOf[IBKRSyncArgs](f.jobs)[0]
			f.flex.err = tc.err
			res, err := jobstest.Run(t, f.db, NewIBKRSyncWorker(f.db, f.svc, f.flex, discard), args,
				&river.InsertOpts{MaxAttempts: tc.attempts})
			if tc.wantKind == "" {
				if err == nil {
					t.Fatal("a pending statement must fail the attempt so River retries")
				}
			} else if res == nil || res.EventKind != tc.wantKind {
				t.Fatalf("result = %+v err=%v", res, err)
			}
			got, err := f.svc.IBKR(ctx, a)
			if err != nil || got.ID != c.ID || got.Status != tc.wantStatus || got.ErrorCode != tc.wantCode {
				t.Errorf("connection = %+v %v", got, err)
			}
			var im Import
			if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
				var err error
				im, err = getImport(ctx, tx, args.ImportID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			if im.Status != tc.wantRun || im.ErrorCode != tc.wantCode {
				t.Errorf("run = %+v", im)
			}
			// What IBKR answered stays on the run, so a failing sync says why.
			var fe *FlexError
			if errors.As(tc.err, &fe) {
				got := im.Details.FlexError
				if got == nil || got.Code != fe.Code || got.Op != fe.Op || got.Message != fe.Message || got.Attempt != 1 {
					t.Errorf("run's flex error = %+v", got)
				}
			} else if im.Details.FlexError != nil {
				t.Errorf("run's flex error = %+v, want none", im.Details.FlexError)
			}
		})
	}
}

func TestFlexMsgNamesTheCallAndCode(t *testing.T) {
	err := fmt.Errorf("wrapped: %w", &FlexError{Op: "GetStatement", Code: "1017", Message: "x"})
	if got := flexMsg("ibkr flex failed", err); got != "ibkr flex failed: GetStatement 1017" {
		t.Errorf("flexMsg = %q", got)
	}
	if got := flexMsg("ibkr flex failed", ErrFlexPending); got != "ibkr flex failed" {
		t.Errorf("flexMsg = %q", got)
	}
}

// A second press of «Синхронизировать» while a sync of the connection is queued or retrying returns
// that run: two SendRequests on one token invalidate each other's reference code.
func TestIBKRSyncOneAtATime(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	c, err := f.svc.SetIBKR(ctx, a, "123456789012345678901234", "1")
	if err != nil {
		t.Fatal(err)
	}
	first := jobsOf[IBKRSyncArgs](f.jobs)[0]
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO river_job (args, kind, queue, state, attempt, max_attempts)
			VALUES (jsonb_build_object('user_id', $1::text, 'household_id', $2::text, 'connection_id', $3::text,
			'import_id', $4::text), 'invest.ibkr_sync', $5, 'retryable', 1, 5)`,
			a.UserID, a.HouseholdID, c.ID, first.ImportID, jobs.QueueBank)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	im, err := f.svc.SyncIBKR(ctx, a, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if im.ID != first.ImportID || len(jobsOf[IBKRSyncArgs](f.jobs)) != 1 {
		t.Fatalf("second press = run %v, jobs %d; want run %v and no new job", im.ID, len(jobsOf[IBKRSyncArgs](f.jobs)), first.ImportID)
	}
	// Once the job is done, a press queues a new sync again.
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'invest.ibkr_sync'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	im, err = f.svc.SyncIBKR(ctx, a, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if im.ID == first.ImportID || len(jobsOf[IBKRSyncArgs](f.jobs)) != 2 {
		t.Fatalf("after the job finished: run %v, jobs %d", im.ID, len(jobsOf[IBKRSyncArgs](f.jobs)))
	}
}

func TestIBKRDailyFanOut(t *testing.T) {
	f := newFixture(t)
	for _, s := range []scope.Scope{f.hh.A, f.hh.B} {
		if _, err := f.svc.SetIBKR(ctx, s, "123456789012345678901234", "1"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE ibkr_connections SET status = 'needs_token'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.jobs.args = nil
	if _, err := jobstest.Run(t, f.db, NewIBKRDailyWorker(f.db, f.jobs), IBKRDailyArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	if len(syncs) != 1 || syncs[0].Scope() != f.hh.A || syncs[0].ImportID != uuid.Nil {
		t.Fatalf("fan-out = %+v", syncs)
	}
	// A scheduled run opens its own import; a retry (attempt > 1) continues the newest open one.
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	f.flex.err = ErrFlexPending
	if _, err := jobstest.Run(t, f.db, w, syncs[0], nil); err == nil {
		t.Fatal("pending must fail the attempt")
	}
	ims, _ := f.svc.Imports(ctx, f.hh.A, ListMine)
	if len(ims) != 2 || ims[0].Status != ImportRunning {
		t.Fatalf("imports = %+v", ims)
	}
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		id, err := openIBKRImport(ctx, tx, f.hh.A, syncs[0].ConnectionID, true)
		if err == nil && id != ims[0].ID {
			t.Errorf("resume opened %s, want %s", id, ims[0].ID)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A new scheduled run closes the interrupted one instead of leaving it "running" for ever.
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := openIBKRImport(ctx, tx, f.hh.A, syncs[0].ConnectionID, false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ims, _ = f.svc.Imports(ctx, f.hh.A, ListMine)
	var running, interrupted int
	for _, im := range ims {
		switch {
		case im.Status == ImportRunning:
			running++
		case im.Status == ImportFailed && im.ErrorCode == "interrupted":
			interrupted++
		}
	}
	if running != 1 || interrupted < 1 {
		t.Fatalf("after a fresh run: running=%d interrupted=%d (%+v)", running, interrupted, ims)
	}

	// A sync nobody finished (its job died with the process) reads as failed after a day; the
	// row itself is left alone. A PDF import as old is still waiting for its job (snoozed while
	// the LLM budget is spent) and stays pending.
	var pdfRun uuid.UUID
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		if pdfRun, err = insertImport(ctx, tx, f.hh.A, scope.Private, nil, SourcePDF, ImportQueued, "statement.pdf", nil); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE broker_imports SET created_at = now() - interval '3 days'
			WHERE status IN ('queued', 'running')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ims, _ = f.svc.Imports(ctx, f.hh.A, ListMine)
	var stalled int
	for _, im := range ims {
		if im.ID == pdfRun {
			if im.Status != ImportQueued || im.ErrorCode != "" {
				t.Fatalf("a waiting PDF import reads as %s/%s", im.Status, im.ErrorCode)
			}
			continue
		}
		if im.Status == ImportRunning || im.Status == ImportQueued {
			t.Fatalf("a run three days old still reads as %s: %+v", im.Status, im)
		}
		if im.Status == ImportFailed && im.ErrorCode == "stalled" {
			stalled++
		}
	}
	if stalled != 1 {
		t.Fatalf("stale runs read as failed/stalled = %d, want 1 (%+v)", stalled, ims)
	}

	// When River gives up on the last attempt for a reason the sync did not record, the run is
	// closed instead of staying "running".
	broken := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard).WithHistoryStart(failingHistory{})
	if _, err := jobstest.Run(t, f.db, broken, syncs[0], &river.InsertOpts{MaxAttempts: 1}); err == nil {
		t.Fatal("a failing history start must fail the attempt")
	}
	ims, _ = f.svc.Imports(ctx, f.hh.A, ListMine)
	if ims[0].Status != ImportFailed || ims[0].ErrorCode != "stalled" || ims[0].FinishedAt == nil {
		t.Fatalf("abandoned run = %+v, want failed/stalled with a finish time", ims[0])
	}

	// River's Timeout fired on the last attempt: the job's ctx is already cancelled, and the run
	// is still closed.
	var open uuid.UUID
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		open, err = openIBKRImport(ctx, tx, f.hh.A, syncs[0].ConnectionID, false)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	timedOut, cancel := context.WithCancel(scope.With(ctx, f.hh.A))
	cancel()
	broken.abandon(timedOut, open)
	var closed Import
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		var err error
		closed, err = getImport(ctx, tx, open)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if closed.Status != ImportFailed || closed.ErrorCode != "stalled" || closed.FinishedAt == nil {
		t.Fatalf("run abandoned after a timeout = %+v, want failed/stalled with a finish time", closed)
	}
}

type failingHistory struct{}

func (failingHistory) HistoryStart(context.Context, scope.Scope) (time.Time, error) {
	return time.Time{}, errors.New("history unavailable")
}

const pdfDividend = `{"document_kind":"income_statement","events":[
  {"kind":"dividend","isin":"IE00BK5BQT80","name":"Xtrackers MSCI World","date":"2026-02-17","quantity":"4.5","price_eur":null,
   "amount_eur":"12.40","fee_eur":null,"kapest_eur":"2.15","soli_eur":"0.12","kist_eur":null,"foreign_tax_eur":null,"reference":"A1"}],
  "tax_statement":null}`

const pdfCertificate = `{"document_kind":"annual_tax_statement","events":[],"tax_statement":{"year":2026,
  "capital_income":"-189.10","stock_gains":"0","stock_losses":"201.50","other_losses":"0","exemption_used":"0",
  "kapest":"2.15","soli":"0.12","kist":"0","foreign_tax_credited":"0"}}`

func TestImportPDF(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	csv, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ImportPDF(ctx, a, ImportFile{Data: []byte("not a pdf")}); !errors.Is(err, ErrBadFile) {
		t.Errorf("non-PDF: %v", err)
	}
	pdf := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")
	run := func(extraction string) Import {
		t.Helper()
		f.ex.json = extraction
		im, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "abrechnung.pdf", Data: pdf})
		if err != nil || im.Status != ImportQueued || im.DocumentID == nil || *im.AccountID != *csv.AccountID {
			t.Fatalf("queued = %+v %v", im, err)
		}
		args := jobsOf[PDFArgs](f.jobs)
		if _, err := jobstest.Run(t, f.db, NewPDFWorker(f.db, f.svc, f.ex, discard), args[len(args)-1], nil); err != nil {
			t.Fatal(err)
		}
		var out Import
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			var err error
			out, err = getImport(ctx, tx, im.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	// The PDF of the CSV's dividend adds the tax split to that event instead of a duplicate.
	im := run(pdfDividend)
	if im.Status != ImportDone || im.Added != 0 || im.Duplicates != 1 {
		t.Fatalf("pdf import = %+v", im)
	}
	if f.ex.req.Task != PDFExtractionTask || f.ex.req.Policy.AllowFallback || len(f.ex.req.Attachments) != 1 {
		t.Errorf("extract request = %+v", f.ex.req)
	}
	ci, _ := f.svc.CapitalIncome(ctx, a, 2026)
	w := ci.Accounts[0].Withheld
	eqDec(t, "kapest from pdf", w.KapESt, "2.15")
	if !w.Split {
		t.Errorf("withheld = %+v", w)
	}
	im = run(pdfCertificate)
	if im.Status != ImportDone || im.Added != 1 {
		t.Fatalf("certificate import = %+v", im)
	}
	rep, _ := f.svc.Income(ctx, a, ListAll, 2026)
	r := rep.Accounts[0]
	st := r.Income.Statement
	if st == nil || st.Confirmed || !st.StockLosses.Equal(d("201.5")) || r.StatementID == nil {
		t.Fatalf("statement = %+v", st)
	}
	if err := f.svc.ConfirmTaxStatement(ctx, f.hh.B, *r.StatementID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse confirm: %v", err)
	}
	if err := f.svc.ConfirmTaxStatement(ctx, a, *r.StatementID); err != nil {
		t.Fatal(err)
	}
	ci, _ = f.svc.CapitalIncome(ctx, a, 2026)
	if got := ci.Accounts[0]; !got.Statement.Confirmed || got.ExemptionUsedEstimated || !got.NetKAP().Equal(d("-189.1")) {
		t.Errorf("after confirm = %+v", got)
	}

	f.ex.err = llm.ErrRefused
	f.ex.json = ""
	im = run("")
	if im.Status != ImportFailed || im.ErrorCode != "extraction_failed" {
		t.Errorf("refused extraction = %+v", im)
	}
}

func TestSetPriceRevalues(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	if _, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Data: readFixture(t, "tr_export.batch.json")}); err != nil {
		t.Fatal(err)
	}
	ps, _ := f.svc.Positions(ctx, a, ListAll, nil)
	var etf Position
	for _, p := range ps {
		if p.Instrument.ISIN == "IE00BK5BQT80" {
			etf = p
		}
	}
	if err := f.svc.SetPrice(ctx, a, etf.Instrument.ID, day("2026-11-19"), d("120")); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetPrice(ctx, a, etf.Instrument.ID, day("2027-01-01"), d("120")); !errors.Is(err, ErrInvalid) {
		t.Errorf("future price: %v", err)
	}
	ps, _ = f.svc.Positions(ctx, a, ListAll, &etf.AccountID)
	for _, p := range ps {
		if p.Instrument.ISIN == "IE00BK5BQT80" && (p.PriceSource != "mark" || !p.ValueEUR().Equal(d("540"))) {
			t.Errorf("revalued = %+v value %s", p, p.ValueEUR())
		}
	}
}

func TestChunkerAndResolvers(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	page, _ := f.svc.Events(ctx, a, EventFilter{})
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		chunks, err := Chunker{}.Chunks(ctx, tx, *im.AccountID)
		if err != nil {
			return err
		}
		if len(chunks) != 1 || !strings.Contains(chunks[0].Content, "IE00BK5BQT80") || chunks[0].OwnerID != a.UserID ||
			chunks[0].Visibility != scope.Private {
			t.Errorf("chunks = %+v", chunks)
		}
		none, err := Chunker{}.Chunks(ctx, tx, uuid.New())
		if err != nil || none != nil {
			t.Errorf("missing account: %v %v", none, err)
		}
		accts, err := AccountResolver{}.Resolve(ctx, tx, []uuid.UUID{*im.AccountID})
		if err != nil || len(accts) != 1 || accts[0].Title != "Trade Republic" {
			t.Errorf("account refs = %+v %v", accts, err)
		}
		evs, err := EventResolver{}.Resolve(ctx, tx, []uuid.UUID{page.Items[0].ID})
		if err != nil || len(evs) != 1 || !strings.Contains(evs[0].Title, "sell") {
			t.Errorf("event refs = %+v %v", evs, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		refs, err := EventResolver{}.Resolve(ctx, tx, []uuid.UUID{page.Items[0].ID})
		if err != nil || len(refs) != 0 {
			t.Errorf("spouse resolves a private event: %+v %v", refs, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
