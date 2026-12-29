package invest

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dayPtr(s string) *time.Time {
	t := day(s)
	return &t
}

func TestPlanWindows(t *testing.T) {
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name     string
		hs       string
		from, to *time.Time
		want     []string // "from..to"
	}{
		{"first sync backfills to yesterday, oldest first", "2025-01-01", nil, nil,
			[]string{"2025-01-01..2025-11-19", "2025-11-20..2026-11-19"}},
		{"first sync, short history", "2026-11-01", nil, nil, []string{"2026-11-01..2026-11-19"}},
		{"history start in the future", "2027-01-01", nil, nil, []string{"2026-11-19..2026-11-19"}},
		{"later sync re-reads the last week", "2025-01-01", dayPtr("2025-01-01"), dayPtr("2026-11-19"),
			[]string{"2026-11-12..2026-11-19"}},
		{"history start moved earlier: only the gap, newest first", "2023-06-01", dayPtr("2025-01-01"), dayPtr("2026-11-19"),
			[]string{"2024-01-02..2024-12-31", "2023-06-01..2024-01-01", "2026-11-12..2026-11-19"}},
		{"history start moved later: nothing older", "2026-11-15", dayPtr("2025-01-01"), dayPtr("2026-11-19"),
			[]string{"2026-11-15..2026-11-19"}},
		{"long offline: split", "2024-01-01", dayPtr("2024-01-01"), dayPtr("2025-01-10"),
			[]string{"2025-01-03..2025-11-19", "2025-11-20..2026-11-19"}},
		{"continuation: the overlap does not cost an extra window", "2025-01-01", dayPtr("2025-01-01"), dayPtr("2025-11-19"),
			[]string{"2025-11-20..2026-11-19"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := planWindows(day(tc.hs), tc.from, tc.to, now)
			var s []string
			for _, w := range got {
				if w.Days() > MaxFlexRangeDays {
					t.Errorf("window %v longer than %d days", w, MaxFlexRangeDays)
				}
				s = append(s, w.From.Format(time.DateOnly)+".."+w.To.Format(time.DateOnly))
			}
			if strings.Join(s, " ") != strings.Join(tc.want, " ") {
				t.Errorf("windows = %v, want %v", s, tc.want)
			}
		})
	}
}

func snap(dayStr string, pos ...HeldPosition) HoldingSnapshot {
	s := HoldingSnapshot{Day: day(dayStr), Positions: map[string]HeldPosition{}}
	for _, p := range pos {
		s.Positions[p.ISIN] = p
	}
	return s
}

// heldAll is a ledger that has held qty of isin since long before any snapshot.
func heldAll(isin, qty string) netHoldings {
	return netHoldings{isin: {{day: day("2000-01-01"), qty: d(qty)}}}
}

func TestReconcileStep(t *testing.T) {
	const aapl, vwce = "US0378331005", "IE00BK5BQT80"
	award := HeldPosition{ISIN: aapl, Quantity: d("0.0063"), Currency: "USD", FX: d("0.9"), MarkPrice: d("91.2"),
		CostMoney: d("0.567")}
	t.Run("award without a trade", func(t *testing.T) {
		snaps := []HoldingSnapshot{snap("2026-08-04"), snap("2026-08-05", award), snap("2026-08-06", award)}
		ins, del := reconcileStep(snaps, nil, nil, map[string]bool{}, false)
		if len(del) != 0 || len(ins) != 1 {
			t.Fatalf("ins=%+v del=%v", ins, del)
		}
		e := ins[0]
		if e.Kind != KindTransferIn || !e.TradeDate.Equal(day("2026-08-05")) || !e.Quantity.Equal(d("0.0063")) || e.Currency != "USD" {
			t.Fatalf("transfer = %+v", e)
		}
		eqDec(t, "cost EUR", e.AmountEUR, "0.51") // 0.567 USD × 0.9
		if !strings.HasPrefix(e.SourceID, reconSourcePrefix) {
			t.Errorf("source id %q", e.SourceID)
		}
	})
	t.Run("closed in IBKR: transfer out", func(t *testing.T) {
		snaps := []HoldingSnapshot{snap("2026-11-18", award), snap("2026-11-19"), snap("2026-11-20")}
		ins, _ := reconcileStep(snaps, heldAll(aapl, "0.0063"), nil, map[string]bool{}, false)
		if len(ins) != 1 || ins[0].Kind != KindTransferOut || !ins[0].TradeDate.Equal(day("2026-11-19")) || !ins[0].AmountEUR.IsZero() {
			t.Fatalf("ins = %+v", ins)
		}
	})
	t.Run("partial history: dated at the position's open date", func(t *testing.T) {
		p := HeldPosition{ISIN: vwce, Quantity: d("10"), Currency: "EUR", FX: d("1"), MarkPrice: d("110"),
			CostMoney: d("1000"), OpenDate: day("2024-03-01")}
		snaps := []HoldingSnapshot{snap("2025-01-02", p), snap("2025-01-03", p)}
		ins, _ := reconcileStep(snaps, heldAll(vwce, "6"), nil, map[string]bool{}, false)
		if len(ins) != 1 || ins[0].Kind != KindTransferIn || !ins[0].Quantity.Equal(d("4")) || !ins[0].TradeDate.Equal(day("2024-03-01")) {
			t.Fatalf("ins = %+v", ins)
		}
		eqDec(t, "cost of 4 of 10 at 1000", ins[0].AmountEUR, "400")
	})
	t.Run("no cost basis: valued at the mark", func(t *testing.T) {
		p := HeldPosition{ISIN: vwce, Quantity: d("2"), Currency: "EUR", FX: d("1"), MarkPrice: d("101")}
		ins, _ := reconcileStep([]HoldingSnapshot{snap("2026-08-06", p)}, nil, nil, map[string]bool{}, false)
		eqDec(t, "value", ins[0].AmountEUR, "202")
	})
	t.Run("matching holdings: nothing", func(t *testing.T) {
		ins, del := reconcileStep([]HoldingSnapshot{snap("2026-08-06", award)}, heldAll(aapl, "0.0063"),
			nil, map[string]bool{}, false)
		if len(ins)+len(del) != 0 {
			t.Fatalf("ins=%+v del=%v", ins, del)
		}
	})
	t.Run("history now explains the transfer: drop it once", func(t *testing.T) {
		old := []reconEvent{{id: uuid.New(), isin: aapl, qty: d("0.0063"), day: day("2026-08-05")}}
		dropped := map[string]bool{}
		ins, del := reconcileStep([]HoldingSnapshot{snap("2026-08-06", award)}, heldAll(aapl, "0.0126"),
			old, dropped, false)
		if len(ins) != 0 || len(del) != 1 || del[0] != old[0].id {
			t.Fatalf("ins=%+v del=%v", ins, del)
		}
		// Once dropped, a remaining difference is booked as a transfer instead.
		ins, del = reconcileStep([]HoldingSnapshot{snap("2026-08-06", award)}, heldAll(aapl, "0.0126"),
			old, dropped, false)
		if len(del) != 0 || len(ins) != 1 || ins[0].Kind != KindTransferOut {
			t.Fatalf("second pass ins=%+v del=%v", ins, del)
		}
	})
}

// ---- the sync job against the database ----

// The statements of the sync tests are what plugins/ibkr reads from its testdata/flex/*.xml
// (testdata/flex/*.json): closed is the account on 2026-11-20 after the award left, old_trade the
// award bought in 2024, current the account on the latest day (the VWCE bought in daily and the
// award).

func notAvailable() ([]byte, error) {
	return nil, &FlexError{Code: "1003", Message: "Statement is not available."}
}

type syncState struct {
	conn      IBKRConnection
	positions map[string]decimal.Decimal
	events    map[EventKind]int
	recon     int
	run       Import
}

func (f *fixture) syncState(t *testing.T, s scope.Scope, importID uuid.UUID) syncState {
	t.Helper()
	var st syncState
	var err error
	if st.conn, err = f.svc.IBKR(ctx, s); err != nil {
		t.Fatal(err)
	}
	ps, err := f.svc.Positions(ctx, s, ListMine, nil)
	if err != nil {
		t.Fatal(err)
	}
	st.positions = map[string]decimal.Decimal{}
	for _, p := range ps {
		st.positions[p.Instrument.ISIN] = p.Quantity
	}
	st.events = map[EventKind]int{}
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT kind, source_id FROM broker_events WHERE owner_id = lh_user_id()`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kind, src string
			if err := rows.Scan(&kind, &src); err != nil {
				return err
			}
			st.events[EventKind(kind)]++
			if strings.HasPrefix(src, reconSourcePrefix) {
				st.recon++
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if importID != uuid.Nil {
			st.run, err = getImport(ctx, tx, importID)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

func (f *fixture) connectIBKR(t *testing.T, s scope.Scope) IBKRSyncArgs {
	t.Helper()
	if _, err := f.svc.SetIBKR(ctx, s, "123456789012345678901234", "987654"); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	return syncs[len(syncs)-1]
}

func (f *fixture) manualSync(t *testing.T, s scope.Scope) IBKRSyncArgs {
	t.Helper()
	c, err := f.svc.IBKR(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	return f.syncConn(t, s, c.ID)
}

// syncConn queues a manual sync of one connection and returns its job.
func (f *fixture) syncConn(t *testing.T, s scope.Scope, id uuid.UUID) IBKRSyncArgs {
	t.Helper()
	if _, err := f.svc.SyncIBKR(ctx, s, id); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	return syncs[len(syncs)-1]
}

func rangesOf(f *fakeFlex) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.ranges {
		out = append(out, r.From.Format(time.DateOnly)+".."+r.To.Format(time.DateOnly))
	}
	f.ranges = nil
	return out
}

func TestIBKRSyncBackfillReconcileAndResync(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	daily := flexFixture(t, "daily")
	cutoff := day("2026-01-01")
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(cutoff) {
			return notAvailable() // before the account existed
		}
		return daily, nil
	}
	args := f.connectIBKR(t, a)
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)

	// 1. First sync: history_start (2025-01-01) .. yesterday in yearly windows, oldest first.
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2025-01-01..2025-11-19 2025-11-20..2026-11-19" {
		t.Fatalf("ranges = %v", got)
	}
	st := f.syncState(t, a, args.ImportID)
	if st.conn.Status != IBKRActive || st.conn.ErrorCode != "" || st.conn.CoveredFrom == nil ||
		!st.conn.CoveredFrom.Equal(day("2025-01-01")) || !st.conn.CoveredTo.Equal(day("2026-11-19")) {
		t.Fatalf("connection = %+v", st.conn)
	}
	// The deposit, the buy and the award (no trade anywhere) are all there.
	if st.events[KindDeposit] != 1 || st.events[KindBuy] != 1 || st.events[KindTransferIn] != 1 || st.recon != 1 {
		t.Fatalf("events = %+v recon=%d", st.events, st.recon)
	}
	if q := st.positions["US0378331005"]; !q.Equal(d("0.0063")) {
		t.Errorf("fractional award position = %s", q)
	}
	if q := st.positions["IE00BK5BQT80"]; !q.Equal(d("2")) {
		t.Errorf("VWCE position = %s", q)
	}
	run := st.run
	if run.Status != ImportDone || run.Added != 2 || run.ErrorCode != "" || run.AccountID == nil {
		t.Fatalf("run = %+v", run)
	}
	det := run.Details
	if det.Windows != 2 || det.Unavailable != 1 || det.Statements != 4 || det.From != "2026-08-04" || det.To != "2026-08-06" ||
		det.Reconciled != 1 || det.Cash.Read != 2 || det.Trades.Read != 2 || det.Notice != "" {
		t.Errorf("details = %+v", det)
	}
	ps, _ := f.svc.Positions(ctx, a, ListMine, nil)
	for _, p := range ps {
		if p.Instrument.ISIN == "US0378331005" {
			// Valued at IBKR's mark of 2026-08-06: 0.0063 × 92 × 0.91.
			if p.PriceEUR == nil || !p.ValueEUR().Equal(d("0.53")) {
				t.Errorf("award value = %s (price %v)", p.ValueEUR(), p.PriceEUR)
			}
			eqDec(t, "award cost", p.CostEUR, "0.51")
		}
	}
	got, err := f.svc.IBKR(ctx, a)
	if err != nil || got.LastRun == nil || got.LastRun.ID != args.ImportID {
		t.Fatalf("last run = %+v %v", got.LastRun, err)
	}

	// 2. Re-running overlapping windows creates nothing new.
	args2 := f.manualSync(t, a)
	if _, err := jobstest.Run(t, f.db, w, args2, nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2026-11-12..2026-11-19" {
		t.Fatalf("incremental ranges = %v", got)
	}
	st2 := f.syncState(t, a, args2.ImportID)
	if st2.run.Added != 0 || st2.run.Duplicates != 2 || st2.recon != 1 || len(st2.events) != 3 || st2.run.Details.Reconciled != 0 {
		t.Fatalf("re-run = %+v events=%+v", st2.run, st2.events)
	}

	// 3. history_start moved earlier: only the missing year is asked for; the old trade it brings
	// explains the award, so the reconciling transfer goes away.
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2025-01-01")) {
			return flexFixture(t, "old_trade"), nil
		}
		return flexFixture(t, "current"), nil
	}
	w.WithHistoryStart(identport.Fixed(day("2024-01-01")))
	args3 := f.manualSync(t, a)
	if _, err := jobstest.Run(t, f.db, w, args3, nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2024-01-02..2024-12-31 2024-01-01..2024-01-01 2026-11-12..2026-11-19" {
		t.Fatalf("gap ranges = %v", got)
	}
	st3 := f.syncState(t, a, args3.ImportID)
	if st3.recon != 0 || st3.events[KindBuy] != 2 || !st3.positions["US0378331005"].Equal(d("0.0063")) ||
		!st3.conn.CoveredFrom.Equal(day("2024-01-01")) {
		t.Fatalf("after gap: recon=%d events=%+v positions=%+v conn=%+v", st3.recon, st3.events, st3.positions, st3.conn)
	}

	// 4. The position left IBKR without a sale: a transfer out, idempotent on the next run.
	f.flex.respond = func(FlexRange) ([]byte, error) { return flexFixture(t, "closed"), nil }
	for range 2 {
		args4 := f.manualSync(t, a)
		if _, err := jobstest.Run(t, f.db, w, args4, nil); err != nil {
			t.Fatal(err)
		}
	}
	st4 := f.syncState(t, a, uuid.Nil)
	if _, ok := st4.positions["US0378331005"]; ok || st4.events[KindTransferOut] != 1 || !st4.positions["IE00BK5BQT80"].Equal(d("2")) {
		t.Fatalf("after close: positions=%+v events=%+v", st4.positions, st4.events)
	}

	// The spouse sees none of it: connection, coverage, run counts, account, events, positions.
	b := f.hh.B
	if _, err := f.svc.IBKR(ctx, b); !errors.Is(err, ErrNoIBKR) {
		t.Errorf("spouse sees the connection: %v", err)
	}
	if ims, _ := f.svc.Imports(ctx, b, ListAll); len(ims) != 0 {
		t.Errorf("spouse sees runs: %+v", ims)
	}
	if ps, _ := f.svc.Positions(ctx, b, ListAll, nil); len(ps) != 0 {
		t.Errorf("spouse sees positions: %+v", ps)
	}
	if accts, _ := f.svc.ListAccounts(ctx, b, ListAll); len(accts) != 0 {
		t.Errorf("spouse sees accounts: %+v", accts)
	}
	var n int
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM broker_events) + (SELECT count(*) FROM ibkr_connections) +
			(SELECT count(*) FROM broker_imports) + (SELECT count(*) FROM instrument_prices)`).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("spouse sees %d rows (%v)", n, err)
	}
}

func TestIBKRSyncLatestUnavailable(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.flex.respond = func(FlexRange) ([]byte, error) { return notAvailable() }
	args := f.connectIBKR(t, a)
	if _, err := jobstest.Run(t, f.db, NewIBKRSyncWorker(f.db, f.svc, f.flex, discard), args, nil); err != nil {
		t.Fatal(err)
	}
	st := f.syncState(t, a, args.ImportID)
	if st.conn.Status != IBKRError || st.conn.ErrorCode != "statement_unavailable" {
		t.Errorf("connection = %+v", st.conn)
	}
	// The older window is covered (before the account existed); the latest is asked again.
	if st.conn.CoveredTo == nil || !st.conn.CoveredTo.Equal(day("2025-11-19")) {
		t.Errorf("covered = %v..%v", st.conn.CoveredFrom, st.conn.CoveredTo)
	}
	if st.run.Status != ImportDone || st.run.ErrorCode != "statement_unavailable" || st.run.Details.Notice != "statement_unavailable" ||
		st.run.Details.Unavailable != 2 {
		t.Errorf("run = %+v", st.run)
	}
}

func TestIBKRSyncNoActivityAndContinuation(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	empty := flexFixture(t, "no_activity")
	f.flex.respond = func(FlexRange) ([]byte, error) { return empty, nil }
	args := f.connectIBKR(t, a)
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	w.budget = 0 // stop starting windows after the first: the job snoozes and continues
	res, err := jobstest.Run(t, f.db, w, args, nil)
	if err != nil || res == nil || res.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("result = %+v %v", res, err)
	}
	st := f.syncState(t, a, args.ImportID)
	if st.run.Status != ImportRunning || st.conn.CoveredTo == nil || !st.conn.CoveredTo.Equal(day("2025-11-19")) {
		t.Fatalf("after the first window: run=%+v conn=%+v", st.run, st.conn)
	}
	rangesOf(f.flex)
	w.budget = time.Hour
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2025-11-20..2026-11-19" {
		t.Errorf("continuation ranges = %v", got)
	}
	st = f.syncState(t, a, args.ImportID)
	if st.run.Status != ImportDone || st.run.Details.Notice != "no_activity" || st.run.Details.Windows != 2 || st.run.Details.Statements != 2 {
		t.Errorf("run = %+v", st.run)
	}
	if st.conn.Status != IBKRActive || st.conn.LastSyncAt == nil {
		t.Errorf("connection = %+v", st.conn)
	}
}

// ---- review regressions ----

func TestReconcileDating(t *testing.T) {
	const sap = "DE0007164600"
	inst := &Instrument{ISIN: sap}
	ev := func(kind EventKind, dayStr, qty string) Event {
		return Event{Kind: kind, TradeDate: day(dayStr), Quantity: d(qty), Instrument: inst}
	}
	pos := func(qty, cost string, open string) HeldPosition {
		p := HeldPosition{ISIN: sap, Quantity: d(qty), Currency: "EUR", FX: d("1"), MarkPrice: d("110"), CostMoney: d(cost)}
		if open != "" {
			p.OpenDate = day(open)
		}
		return p
	}
	t.Run("missing history before a sale: the whole lot, before the sale", func(t *testing.T) {
		net := ledgerNet([]Event{ev(KindSell, "2026-03-02", "4")})
		snaps := []HoldingSnapshot{snap("2026-03-01", pos("10", "1000", "2023-01-05")), snap("2026-03-02", pos("6", "600", ""))}
		ins, _ := reconcileStep(snaps, net, nil, map[string]bool{}, false)
		if len(ins) != 1 || ins[0].Kind != KindTransferIn || !ins[0].Quantity.Equal(d("10")) || !ins[0].TradeDate.Equal(day("2023-01-05")) {
			t.Fatalf("ins = %+v", ins)
		}
		eqDec(t, "cost of 10", ins[0].AmountEUR, "1000")
		// Without an open date: the day before the first snapshot.
		snaps[0] = snap("2026-03-01", pos("10", "1000", ""))
		ins, _ = reconcileStep(snaps, net, nil, map[string]bool{}, false)
		if len(ins) != 1 || !ins[0].TradeDate.Equal(day("2026-02-28")) {
			t.Fatalf("ins = %+v", ins)
		}
	})
	t.Run("held before the range plus a buy inside it: older lot first", func(t *testing.T) {
		net := ledgerNet([]Event{ev(KindBuy, "2026-03-02", "3")})
		snaps := []HoldingSnapshot{snap("2026-03-01", pos("5", "500", "")), snap("2026-03-02", pos("8", "830", ""))}
		ins, _ := reconcileStep(snaps, net, nil, map[string]bool{}, false)
		if len(ins) != 1 || !ins[0].Quantity.Equal(d("5")) || !ins[0].TradeDate.Before(day("2026-03-02")) {
			t.Fatalf("ins = %+v", ins)
		}
		eqDec(t, "cost of 5", ins[0].AmountEUR, "500")
	})
	t.Run("units arrive and partly leave between snapshots: booked before the sale", func(t *testing.T) {
		net := ledgerNet([]Event{ev(KindSell, "2026-08-05", "0.5")})
		snaps := []HoldingSnapshot{snap("2026-08-04"), snap("2026-08-05", pos("0.5", "50", ""))}
		ins, _ := reconcileStep(snaps, net, nil, map[string]bool{}, false)
		if len(ins) != 1 || !ins[0].Quantity.Equal(d("1")) || !ins[0].TradeDate.Equal(day("2026-08-04")) {
			t.Fatalf("ins = %+v", ins)
		}
	})
}

func TestIBKRSyncMissingHistoryKeepsCostBasis(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	stmt := flexFixture(t, "sap_two_days")
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2026-01-01")) {
			return notAvailable()
		}
		return stmt, nil
	}
	args := f.connectIBKR(t, a)
	if _, err := jobstest.Run(t, f.db, NewIBKRSyncWorker(f.db, f.svc, f.flex, discard), args, nil); err != nil {
		t.Fatal(err)
	}
	st := f.syncState(t, a, args.ImportID)
	if !st.positions["DE0007164600"].Equal(d("6")) || st.events[KindTransferIn] != 1 {
		t.Fatalf("positions=%+v events=%+v", st.positions, st.events)
	}
	rep, err := f.svc.Income(ctx, a, ListMine, 2026)
	if err != nil || len(rep.Accounts) != 1 {
		t.Fatalf("income = %+v %v", rep, err)
	}
	// 440 proceeds − 4 × 100 cost: not the whole proceeds.
	eqDec(t, "realized 2026", rep.Accounts[0].Realized, "40")
}

func TestIBKRSyncDoesNotWipeHoldings(t *testing.T) {
	// The day's VWCE buy with its open positions as LOT rows only, or as a SUMMARY row without ISIN.
	tests := []struct {
		name, fixture, notice string
	}{
		{"lot detail only", "buy_lot_detail", ""},
		{"no ISIN field", "buy_no_isin", "positions_unchecked"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			a := f.hh.A
			body := flexFixture(t, tc.fixture)
			f.flex.respond = func(FlexRange) ([]byte, error) { return body, nil }
			args := f.connectIBKR(t, a)
			if _, err := jobstest.Run(t, f.db, NewIBKRSyncWorker(f.db, f.svc, f.flex, discard), args, nil); err != nil {
				t.Fatal(err)
			}
			st := f.syncState(t, a, args.ImportID)
			if !st.positions["IE00BK5BQT80"].Equal(d("2")) || st.events[KindTransferOut] != 0 || st.recon != 0 {
				t.Fatalf("positions=%+v events=%+v", st.positions, st.events)
			}
			if st.run.Details.Notice != tc.notice {
				t.Errorf("notice = %q, want %q", st.run.Details.Notice, tc.notice)
			}
		})
	}
}

func TestIBKRSyncStaleSnapshotDoesNotReconcile(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2026-01-01")) {
			return notAvailable()
		}
		return flexFixture(t, "current"), nil
	}
	args := f.connectIBKR(t, a)
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	before := f.syncState(t, a, uuid.Nil)
	// history_start moves earlier: the gap brings an old, empty holdings list; the latest range
	// has no statement. Holdings must not be "corrected" against the 2024 list.
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2025-01-01")) {
			return flexFixture(t, "empty_2024"), nil
		}
		return notAvailable()
	}
	w.WithHistoryStart(identport.Fixed(day("2024-01-01")))
	args2 := f.manualSync(t, a)
	if _, err := jobstest.Run(t, f.db, w, args2, nil); err != nil {
		t.Fatal(err)
	}
	after := f.syncState(t, a, args2.ImportID)
	if after.events[KindTransferOut] != 0 || after.recon != before.recon || !after.positions["IE00BK5BQT80"].Equal(before.positions["IE00BK5BQT80"]) {
		t.Fatalf("before=%+v after=%+v", before, after)
	}
	if after.run.Details.Notice != "statement_unavailable" || after.run.Details.Reconciled != 0 {
		t.Errorf("details = %+v", after.run.Details)
	}
}
