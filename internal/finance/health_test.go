package finance

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func hdec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestMedianGapDays(t *testing.T) {
	var days []time.Time
	for i := range 9 {
		days = append(days, day("2026-01-01").AddDate(0, 0, 2*i))
	}
	if _, ok := medianGapDays(days); ok {
		t.Error("nine booking days are too few")
	}
	days = append(days, day("2026-01-30"))
	if m, ok := medianGapDays(days); !ok || m != 2 {
		t.Errorf("median = %v %v", m, ok)
	}
}

func TestEvaluateHealth(t *testing.T) {
	conn := uuid.New()
	synced := t0.Add(-time.Hour)
	bal := hdec("929.50")
	acct := Account{ID: uuid.New(), Source: AccountEnableBanking, ConnectionID: &conn, ConnectionStatus: ConnActive,
		Currency: "EUR", Balance: &bal, LastSyncedAt: &synced, CreatedAt: t0.AddDate(0, -1, 0)}
	computed := hdec("950.00")
	in := healthInput{acct: acct, now: t0, synced: true}

	// The first drifting sync is not an alert yet (a booking may land between the two calls).
	h, st, alerts := evaluateHealth(healthRow{}, in, &computed)
	if st != HealthOK || len(alerts) != 0 || h.streak != 1 || h.drift.StringFixed(2) != "-20.50" {
		t.Fatalf("first: %v %v %+v", st, alerts, h)
	}
	// A re-check without a sync does not count.
	in.synced = false
	h, st, alerts = evaluateHealth(h, in, &computed)
	if st != HealthOK || len(alerts) != 0 || h.streak != 1 {
		t.Fatalf("recheck: %v %v %d", st, alerts, h.streak)
	}
	in.synced = true
	h, st, alerts = evaluateHealth(h, in, &computed)
	if st != HealthDrift || len(alerts) != 1 || alerts[0].kind != KindBalanceDrift || alerts[0].payload["drift"] != "-20.50" {
		t.Fatalf("second: %v %+v", st, alerts)
	}
	// Once per episode.
	h, _, alerts = evaluateHealth(h, in, &computed)
	if len(alerts) != 0 {
		t.Fatalf("third: %+v", alerts)
	}
	// Resolved: the streak and the episode end.
	fixed := hdec("929.50")
	h, st, _ = evaluateHealth(h, in, &fixed)
	if st != HealthOK || h.streak != 0 || h.driftSince != nil || h.driftAlerted {
		t.Fatalf("resolved: %v %+v", st, h)
	}

	// Stale: 72 hours without a sync while the consent is active; once per episode; not for a
	// revoked or expired connection.
	old := t0.Add(-80 * time.Hour)
	acct.LastSyncedAt = &old
	in = healthInput{acct: acct, now: t0}
	h, st, alerts = evaluateHealth(healthRow{}, in, nil)
	if st != HealthStale || len(alerts) != 1 || alerts[0].kind != KindSyncStale {
		t.Fatalf("stale: %v %+v", st, alerts)
	}
	if _, _, alerts = evaluateHealth(h, in, nil); len(alerts) != 0 {
		t.Fatalf("stale again: %+v", alerts)
	}
	in.acct.ConnectionStatus = ConnExpired
	if _, st, _ = evaluateHealth(healthRow{}, in, nil); st != HealthOK {
		t.Errorf("expired consent is not stale: %v", st)
	}

	// Gap: bookings every day for a month, then nothing for nine days.
	acct.LastSyncedAt = &synced
	var days []time.Time
	for i := range 30 {
		days = append(days, t0.AddDate(0, 0, -40+i).Truncate(24*time.Hour))
	}
	in = healthInput{acct: acct, now: t0, bookingDays: days}
	h, st, alerts = evaluateHealth(healthRow{}, in, nil)
	if st != HealthGap || len(alerts) != 1 || alerts[0].kind != KindSyncGap || alerts[0].payload["days"] != 11 {
		t.Fatalf("gap: %v %+v", st, alerts)
	}
	if _, _, alerts = evaluateHealth(h, in, nil); len(alerts) != 0 {
		t.Fatalf("gap again: %+v", alerts)
	}
	// An expired or revoked consent delivers nothing: no gap news (the stale check is off too).
	for _, cs := range []ConnectionStatus{ConnExpired, ConnRevoked} {
		in.acct.ConnectionStatus = cs
		if _, st, alerts := evaluateHealth(healthRow{}, in, nil); st != HealthOK || len(alerts) != 0 {
			t.Errorf("gap with a %s consent: %v %+v", cs, st, alerts)
		}
	}
	in.acct.ConnectionStatus = ConnActive
	expired := t0.Add(-time.Hour)
	in.acct.ConsentUntil = &expired
	if _, st, alerts := evaluateHealth(healthRow{}, in, nil); st != HealthOK || len(alerts) != 0 {
		t.Errorf("gap after the consent ran out: %v %+v", st, alerts)
	}
	in.acct.ConsentUntil = nil
	// A file account has the gaps of its uploads.
	in.acct.Source, in.acct.ConnectionID = AccountFile, nil
	if _, st, _ = evaluateHealth(healthRow{}, in, nil); st != HealthOK {
		t.Errorf("file account gap: %v", st)
	}

	// More possible duplicates than before raise an event; the same count does not.
	in = healthInput{acct: acct, now: t0, duplicates: 2}
	h, _, alerts = evaluateHealth(healthRow{}, in, nil)
	if len(alerts) != 1 || alerts[0].kind != KindDuplicateSuspected || h.duplicates != 2 {
		t.Fatalf("duplicates: %+v", alerts)
	}
	if _, _, alerts = evaluateHealth(h, in, nil); len(alerts) != 0 {
		t.Fatalf("duplicates again: %+v", alerts)
	}
}

func TestJudgeDebit(t *testing.T) {
	mk := func(id int, date, amount, cred, mandate, name string) debitTx {
		return debitTx{ID: uuid.NewSHA1(uuid.Nil, []byte{byte(id)}), Date: day(date), Amount: hdec(amount), Creditor: cred,
			Mandate: mandate, Name: name}
	}
	gym := func(id int, date, amount string) debitTx {
		return mk(id, date, amount, "DE98ZZZ09999999999", "M-1", "FitX")
	}
	hist := []debitTx{gym(1, "2026-07-01", "-29.90"), gym(2, "2026-08-01", "-29.90"), gym(3, "2026-09-01", "-31.90"),
		gym(4, "2026-10-01", "-29.90")}

	tests := []struct {
		name   string
		d      debitTx
		reason DebitReason
		median string
	}{
		{"regular", gym(5, "2026-11-01", "-31.00"), "", ""},
		{"jump", gym(5, "2026-11-01", "-89.70"), DebitAmountJump, "29.90"},
		{"new mandate", mk(5, "2026-11-01", "-29.90", "DE98ZZZ09999999999", "M-2", "FitX"), DebitNewMandate, ""},
		{"new creditor", mk(5, "2026-11-01", "-9.99", "DE11ZZZ00000000001", "X-9", "Unknown GmbH"), DebitNewCreditor, ""},
		{"mandate only", mk(5, "2026-11-01", "-9.99", "", "NEW-1", "Somebody"), DebitNewCreditor, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, m, ok := judgeDebit(tc.d, append(hist, tc.d))
			if ok != (tc.reason != "") || r != tc.reason || (tc.median != "" && (m == nil || m.StringFixed(2) != tc.median)) {
				t.Errorf("judge = %v %v %v", r, m, ok)
			}
		})
	}
	// Too little history: no jump.
	if _, _, ok := judgeDebit(gym(9, "2026-11-01", "-99"), []debitTx{gym(1, "2026-07-01", "-29.90"), gym(2, "2026-08-01", "-29.90")}); ok {
		t.Error("jump with two earlier debits")
	}
	// PayPal collects for many merchants: no jump, but a new mandate counts.
	pp := func(id int, date, amount, mandate string) debitTx {
		return mk(id, date, amount, "LU96ZZZ0000000000000000058", mandate, "PayPal Europe")
	}
	ph := []debitTx{pp(1, "2026-07-01", "-10", "P1"), pp(2, "2026-08-01", "-10", "P1"), pp(3, "2026-09-01", "-10", "P1")}
	if _, _, ok := judgeDebit(pp(4, "2026-10-01", "-400", "P1"), append(ph, pp(4, "2026-10-01", "-400", "P1"))); ok {
		t.Error("PayPal amount jump flagged")
	}
	if r, _, _ := judgeDebit(pp(4, "2026-10-01", "-4", "P2"), append(ph, pp(4, "2026-10-01", "-4", "P2"))); r != DebitNewMandate {
		t.Errorf("PayPal new mandate = %v", r)
	}
	// Two debits of a new creditor in one import: only the first is new.
	a, b := mk(7, "2026-11-02", "-5", "DE22ZZZ1", "Q", "New"), mk(8, "2026-11-03", "-5", "DE22ZZZ1", "Q", "New")
	if _, _, ok := judgeDebit(b, []debitTx{a, b}); ok {
		t.Error("second debit of the new creditor flagged again")
	}
	if r, _, _ := judgeDebit(a, []debitTx{a, b}); r != DebitNewCreditor {
		t.Errorf("first = %v", r)
	}
	// The refund right: 8 weeks with a mandate, 13 months without.
	if got := returnBy(mk(1, "2026-11-10", "-1", "C", "M", "")); !got.Equal(day("2027-01-05")) {
		t.Errorf("with mandate: %v", got)
	}
	if got := returnBy(mk(1, "2026-11-10", "-1", "C", "", "")); !got.Equal(day("2027-12-10")) {
		t.Errorf("without mandate: %v", got)
	}
}

// eventPayloads returns the payloads of events of kind about subject, visible to s.
func (f *fixture) eventPayloads(t *testing.T, s scope.Scope, subject uuid.UUID, kind string) []map[string]any {
	t.Helper()
	var out []map[string]any
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT COALESCE(payload, '{}'::jsonb) FROM events
			WHERE subject_id = $1 AND kind = $2 ORDER BY id`, subject, kind)
		if err != nil {
			return err
		}
		raws, err := pgx.CollectRows(rows, pgx.RowTo[json.RawMessage])
		for _, r := range raws {
			var m map[string]any
			if err := json.Unmarshal(r, &m); err != nil {
				return err
			}
			out = append(out, m)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) healthOf(t *testing.T, s scope.Scope, id uuid.UUID) (AccountHealth, bool) {
	t.Helper()
	hs, err := f.svc.FeedHealth(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hs {
		if h.AccountID == id {
			return h, true
		}
	}
	return AccountHealth{}, false
}

// TestFeedGuardDrift: the bank leaves one booking out of its list while its balance has it.
func TestFeedGuardDrift(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	setBalance := func(date, amount string) {
		at := day(date)
		f.provider.balances = []Balance{{Type: "CLBD", Amount: hdec(amount), At: &at}}
	}
	sync := func() {
		t.Helper()
		if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	// History starts mid-month: the balance is not the sum of what was imported. The anchor is
	// the first reported balance, so there is no drift.
	f.provider.txs = []RawTransaction{raw("2026-11-15", "-54.12", "REWE Markt GmbH", "Kartenzahlung"),
		raw("2026-11-16", "4120.00", "Arbeitgeber GmbH", "Gehalt")}
	setBalance("2026-11-17", "1000.00")
	sync()
	sync()
	if h, ok := f.healthOf(t, f.hh.A, acct.ID); !ok || h.Status != HealthOK || h.Drift == nil || !h.Drift.IsZero() || h.Computed.StringFixed(2) != "1000.00" {
		t.Fatalf("after anchor: %+v %v", h, ok)
	}
	// Two new bookings: the bank lists one, its balance has both.
	f.provider.txs = append(f.provider.txs, raw("2026-11-18", "-50.00", "Tankstelle", "Karte"))
	setBalance("2026-11-18", "929.50") // 1000 − 50 − 20.50 (the one left out)
	sync()
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthOK {
		t.Fatalf("one drifting sync is no alert yet: %+v", h)
	}
	sync()
	sync()
	h, _ := f.healthOf(t, f.hh.A, acct.ID)
	if h.Status != HealthDrift || h.Drift == nil || h.Drift.StringFixed(2) != "-20.50" || h.DriftSince == nil {
		t.Fatalf("drift: %+v", h)
	}
	drifts := f.eventPayloads(t, f.hh.A, acct.ID, KindBalanceDrift)
	if len(drifts) != 1 || drifts[0]["drift"] != "-20.50" || drifts[0]["currency"] != "EUR" {
		t.Fatalf("drift events = %+v", drifts)
	}
	// The private account's health and alerts are the owner's only.
	if _, ok := f.healthOf(t, f.hh.B, acct.ID); ok {
		t.Error("the spouse sees a private account's health")
	}
	if got := f.eventPayloads(t, f.hh.B, acct.ID, KindBalanceDrift); len(got) != 0 {
		t.Errorf("the spouse sees the drift event: %+v", got)
	}
	// The missing booking arrives (e.g. from a statement file): the drift ends.
	f.provider.txs = append(f.provider.txs, raw("2026-11-18", "-20.50", "Bäckerei", "Karte"))
	sync()
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthOK || h.Drift == nil || !h.Drift.IsZero() {
		t.Fatalf("after the missing booking: %+v", h)
	}
	// A difference the owner understands: accept the bank's balance.
	setBalance("2026-11-18", "900.00")
	sync()
	sync()
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthDrift {
		t.Fatalf("second episode: %+v", h)
	}
	if n := len(f.eventPayloads(t, f.hh.A, acct.ID, KindBalanceDrift)); n != 2 {
		t.Errorf("drift events after the second episode = %d", n)
	}
	if err := f.svc.AcceptBalance(ctx, f.hh.B, acct.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse accepts: %v", err)
	}
	if err := f.svc.AcceptBalance(ctx, f.hh.A, acct.ID); err != nil {
		t.Fatal(err)
	}
	sync()
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthOK || !h.Drift.IsZero() {
		t.Fatalf("accepted: %+v", h)
	}

	// Sharing the account shares its health with the spouse.
	v := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, acct.ID, AccountPatch{Visibility: &v}); err != nil {
		t.Fatal(err)
	}
	if h, ok := f.healthOf(t, f.hh.B, acct.ID); !ok || !h.Shared {
		t.Errorf("spouse after sharing: %+v %v", h, ok)
	}
}

// TestFeedGuardDriftByBalanceDate: the balance is by date (CLBD is usually yesterday's close), so
// bookings dated after it are not in it yet, and bookings dated on or before the anchor's day are
// in the anchor, whenever they were stored. None of this is drift.
func TestFeedGuardDriftByBalanceDate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	setBalance := func(date, amount string) {
		at := day(date)
		f.provider.balances = []Balance{{Type: "CLBD", Amount: hdec(amount), At: &at}}
	}
	syncOK := func(step, computed string) {
		t.Helper()
		for range 2 {
			if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
				t.Fatal(err)
			}
		}
		h, ok := f.healthOf(t, f.hh.A, acct.ID)
		if !ok || h.Status != HealthOK || h.Drift == nil || !h.Drift.IsZero() || h.Computed.StringFixed(2) != computed ||
			!h.Monitored {
			t.Fatalf("%s: %+v %v", step, h, ok)
		}
	}
	// The anchor sync stores a card payment dated today next to yesterday's closing balance.
	f.provider.txs = []RawTransaction{raw("2026-11-18", "-54.12", "REWE Markt GmbH", "Kartenzahlung"),
		raw("2026-11-20", "-30.00", "Tankstelle", "Karte")}
	setBalance("2026-11-19", "1000.00")
	syncOK("anchor", "1000.00")
	// Later the same day another booking of today arrives; the closing balance is still yesterday's.
	f.provider.txs = append(f.provider.txs, raw("2026-11-20", "-12.00", "Bäckerei", "Karte"))
	syncOK("same day", "1000.00")
	// Next morning today's close has both.
	setBalance("2026-11-20", "958.00")
	syncOK("next day", "958.00")
	// A booking dated before the anchor stored late is already in the anchor.
	f.provider.txs = append(f.provider.txs, raw("2026-11-15", "5.00", "Erstattung", "Gutschrift"))
	syncOK("late old booking", "958.00")
	if got := f.eventPayloads(t, f.hh.A, acct.ID, KindBalanceDrift); len(got) != 0 {
		t.Errorf("drift events = %+v", got)
	}
}

// TestFeedGuardIntradayAnchor: a balance dated the day it is taken (an interim one, as a card
// account reports it) holds only the bookings of that day made so far. The anchor becomes the close
// of the day before, so the bookings of the anchor's day that arrive later count, and an anchor
// stored the old way settles on the next check.
func TestFeedGuardIntradayAnchor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The anchor's day is the day of its database time, so the app's clock runs on that time here.
	var now time.Time
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT now()`).Scan(&now) }); err != nil {
		t.Fatal(err)
	}
	if now = now.UTC(); now.Hour() == 23 && now.Minute() >= 50 {
		t.Skip("too close to midnight: the test's syncs would straddle two days")
	}
	f.clock.Set(now)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	date := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	acct := f.linked(t)
	setBalance := func(offset int, amount string) {
		at := today.AddDate(0, 0, offset)
		f.provider.balances = []Balance{{Type: "ITAV", Amount: hdec(amount), At: &at}}
	}
	syncs := func(n int) {
		t.Helper()
		for range n {
			if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	syncOK := func(step, computed string) {
		t.Helper()
		syncs(2)
		h, ok := f.healthOf(t, f.hh.A, acct.ID)
		if !ok || h.Status != HealthOK || h.Drift == nil || !h.Drift.IsZero() || h.Computed.StringFixed(2) != computed {
			t.Fatalf("%s: %+v %v", step, h, ok)
		}
	}
	// The anchor sync: today's balance has yesterday's bookings and the one of today so far.
	f.provider.txs = []RawTransaction{raw(date(-1), "-14.64", "Muster GmbH", "Karte"),
		raw(date(0), "-5.00", "Bäckerei", "Karte")}
	setBalance(0, "182.19")
	syncOK("anchor", "182.19")
	// Later the same day a purchase and a refund are booked; the balance has them.
	f.provider.txs = append(f.provider.txs, raw(date(0), "-75.00", "Muster GmbH", "Karte"),
		raw(date(0), "61.20", "Muster GmbH", "Erstattung"))
	setBalance(0, "168.39")
	syncOK("same day", "168.39")
	// An anchor stored the old way (today's balance as today's close) settles on the next sync.
	f.db.MustExec(t, f.hh.A, `UPDATE finance_account_health SET anchor_balance = 182.19, anchor_at = $2
		WHERE account_id = $1`, acct.ID, today)
	syncOK("old anchor", "168.39")
	// Next day.
	f.clock.Advance(24 * time.Hour)
	f.provider.txs = append(f.provider.txs, raw(date(1), "-11.90", "Muster GmbH", "Karte"))
	setBalance(1, "156.49")
	syncOK("next day", "156.49")
	if got := f.eventPayloads(t, f.hh.A, acct.ID, KindBalanceDrift); len(got) != 0 {
		t.Errorf("drift events = %+v", got)
	}
	// A real difference: the drift names it, «accept balance» re-anchors on today's balance and
	// the bookings after it count again.
	setBalance(1, "150.00")
	syncs(2)
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthDrift || h.Drift.StringFixed(2) != "-6.49" {
		t.Fatalf("drift: %+v", h)
	}
	if err := f.svc.AcceptBalance(ctx, f.hh.A, acct.ID); err != nil {
		t.Fatal(err)
	}
	f.provider.txs = append(f.provider.txs, raw(date(1), "-2.00", "Bäckerei", "Karte"))
	setBalance(1, "148.00")
	syncOK("accepted", "148.00")
}

// TestFeedGuardIntradayAnchorFutureBooking: a sync on a weekend stores a booking dated the next
// working day that the weekend's balance does not have yet. Settling the anchor leaves it out, so
// the weekend syncs agree with the bank and the booking counts once the balance reaches its day.
func TestFeedGuardIntradayAnchorFutureBooking(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var now time.Time
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, `SELECT now()`).Scan(&now) }); err != nil {
		t.Fatal(err)
	}
	if now = now.UTC(); now.Hour() == 23 && now.Minute() >= 50 {
		t.Skip("too close to midnight: the test's syncs would straddle two days")
	}
	f.clock.Set(now)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	date := func(offset int) string { return today.AddDate(0, 0, offset).Format(time.DateOnly) }
	acct := f.linked(t)
	setBalance := func(offset int, amount string) {
		at := today.AddDate(0, 0, offset)
		f.provider.balances = []Balance{{Type: "ITAV", Amount: hdec(amount), At: &at}}
	}
	syncOK := func(step, computed string) {
		t.Helper()
		for range 2 {
			if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
				t.Fatal(err)
			}
		}
		h, ok := f.healthOf(t, f.hh.A, acct.ID)
		if !ok || h.Status != HealthOK || h.Drift == nil || !h.Drift.IsZero() || h.Computed.StringFixed(2) != computed {
			t.Fatalf("%s: %+v %v", step, h, ok)
		}
	}
	f.provider.txs = []RawTransaction{raw(date(-1), "-14.64", "Muster GmbH", "Karte"),
		raw(date(0), "-5.00", "Bäckerei", "Karte"), raw(date(2), "-30.00", "Muster GmbH", "Lastschrift")}
	setBalance(0, "182.19")
	syncOK("anchor", "182.19")
	f.clock.Advance(24 * time.Hour)
	setBalance(1, "182.19")
	syncOK("next day", "182.19")
	f.clock.Advance(24 * time.Hour)
	setBalance(2, "152.19")
	syncOK("booking's day", "152.19")
	if got := f.eventPayloads(t, f.hh.A, acct.ID, KindBalanceDrift); len(got) != 0 {
		t.Errorf("drift events = %+v", got)
	}
}

func TestFeedGuardStale(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	at := day("2026-11-19")
	f.provider.balances = []Balance{{Type: "CLBD", Amount: hdec("10.00"), At: &at}}
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CheckFeedHealth(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthOK {
		t.Fatalf("fresh: %+v", h)
	}
	f.clock.Advance(73 * time.Hour)
	for range 2 {
		if err := f.svc.CheckFeedHealth(ctx, f.hh.A); err != nil {
			t.Fatal(err)
		}
	}
	h, _ := f.healthOf(t, f.hh.A, acct.ID)
	if h.Status != HealthStale || h.StaleSince == nil {
		t.Fatalf("stale: %+v", h)
	}
	if got := f.eventPayloads(t, f.hh.A, acct.ID, KindSyncStale); len(got) != 1 {
		t.Fatalf("stale events = %+v (once per episode)", got)
	}
	// The spouse's check touches only her own accounts.
	if err := f.svc.CheckFeedHealth(ctx, f.hh.B); err != nil {
		t.Fatal(err)
	}
	if got := f.eventPayloads(t, f.hh.B, acct.ID, KindSyncStale); len(got) != 0 {
		t.Errorf("spouse sees stale events: %+v", got)
	}
	// A sync ends it.
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if h, _ := f.healthOf(t, f.hh.A, acct.ID); h.Status != HealthOK || h.StaleSince != nil {
		t.Fatalf("after sync: %+v", h)
	}
}

func TestDebitWatchdog(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	debit := func(date, amount, name, cred, mandate string) RawTransaction {
		r := raw(date, amount, name, "Lastschrift")
		r.CreditorID, r.MandateRef = cred, mandate
		return r
	}
	at := day("2026-11-20")
	f.provider.balances = []Balance{{Type: "CLBD", Amount: hdec("500.00"), At: &at}}
	// The first import is history: nothing is judged.
	f.provider.txs = []RawTransaction{
		debit("2026-08-03", "-39.99", "Telekom", "DE12ZZZ00000000001", "TK-1"),
		debit("2026-09-03", "-39.99", "Telekom", "DE12ZZZ00000000001", "TK-1"),
		debit("2026-10-03", "-39.99", "Telekom", "DE12ZZZ00000000001", "TK-1"),
		debit("2026-11-03", "-39.99", "Telekom", "DE12ZZZ00000000001", "TK-1"),
		debit("2026-11-05", "-12.00", "Old Creditor", "DE34ZZZ00000000002", "OC-1"),
	}
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if ds, _ := f.svc.DebitAlerts(ctx, f.hh.A, true); len(ds) != 0 {
		t.Fatalf("history judged: %+v", ds)
	}
	// New bookings: a creditor never seen, a bill far above the usual, a regular one.
	f.provider.txs = append(f.provider.txs,
		debit("2026-11-19", "-49.00", "Taxfix Plus", "DE56ZZZ00000000003", "TFX-77"),
		debit("2026-11-20", "-119.97", "Telekom", "DE12ZZZ00000000001", "TK-1"),
		debit("2026-11-20", "-12.00", "Old Creditor", "DE34ZZZ00000000002", "OC-1"),
	)
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	ds, err := f.svc.DebitAlerts(ctx, f.hh.A, false)
	if err != nil || len(ds) != 2 {
		t.Fatalf("alerts = %+v %v", ds, err)
	}
	byReason := map[DebitReason]DebitAlert{}
	for _, d := range ds {
		byReason[d.Reason] = d
	}
	nc, jump := byReason[DebitNewCreditor], byReason[DebitAmountJump]
	if nc.Name != "Taxfix Plus" || !nc.ReturnBy.Equal(day("2027-01-14")) || !nc.WithMandate || nc.Amount.StringFixed(2) != "-49.00" {
		t.Errorf("new creditor = %+v", nc)
	}
	if jump.Name != "Telekom" || jump.Median == nil || jump.Median.StringFixed(2) != "39.99" || !jump.ReturnBy.Equal(day("2027-01-15")) {
		t.Errorf("jump = %+v", jump)
	}
	evs := f.eventPayloads(t, f.hh.A, nc.TransactionID, KindDebitAlert)
	if len(evs) != 1 || evs[0]["reason"] != "new_creditor" || evs[0]["return_by"] != "2027-01-14" {
		t.Errorf("debit events = %+v", evs)
	}
	// Re-syncing the same bookings raises nothing again.
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := f.eventPayloads(t, f.hh.A, nc.TransactionID, KindDebitAlert); len(got) != 1 {
		t.Errorf("events after re-sync = %d", len(got))
	}
	// Private account: the spouse sees neither the findings nor their events.
	if ds, _ := f.svc.DebitAlerts(ctx, f.hh.B, true); len(ds) != 0 {
		t.Errorf("spouse sees findings: %+v", ds)
	}
	if got := f.eventPayloads(t, f.hh.B, nc.TransactionID, KindDebitAlert); len(got) != 0 {
		t.Errorf("spouse sees debit events: %+v", got)
	}
	// Shared: both see them; only the owner dismisses.
	v := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, f.hh.A, acct.ID, AccountPatch{Visibility: &v}); err != nil {
		t.Fatal(err)
	}
	if ds, _ := f.svc.DebitAlerts(ctx, f.hh.B, false); len(ds) != 2 || !ds[0].Shared {
		t.Fatalf("spouse after sharing: %+v", ds)
	}
	if err := f.svc.DismissDebitAlert(ctx, f.hh.B, nc.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse dismiss: %v", err)
	}
	if err := f.svc.DismissDebitAlert(ctx, f.hh.A, nc.ID); err != nil {
		t.Fatal(err)
	}
	if ds, _ := f.svc.DebitAlerts(ctx, f.hh.A, false); len(ds) != 1 || ds[0].Reason != DebitAmountJump {
		t.Errorf("after dismiss: %+v", ds)
	}
	// All findings: the open ones first (the list is capped).
	if ds, _ := f.svc.DebitAlerts(ctx, f.hh.A, true); len(ds) != 2 || ds[0].Dismissed || !ds[1].Dismissed {
		t.Errorf("all: %+v", ds)
	}
}

// TestFeedHealthPort: the forecast's view.
func TestFeedHealthPort(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	acct := f.linked(t)
	at := day("2026-11-19")
	f.provider.balances = []Balance{{Type: "CLBD", Amount: hdec("10.00"), At: &at}}
	if _, err := f.bank.Sync(ctx, f.hh.A, acct.ID, nil, false); err != nil {
		t.Fatal(err)
	}
	r := feedHealthReader{svc: f.svc}
	hs, err := r.AccountHealth(ctx, f.hh.A)
	if err != nil || len(hs) != 1 || !hs[0].Reliable || hs[0].Status != "ok" || hs[0].Balance.StringFixed(2) != "10.00" {
		t.Fatalf("port = %+v %v", hs, err)
	}
	f.clock.Advance(100 * time.Hour)
	if err := f.svc.CheckFeedHealth(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if hs, _ := r.AccountHealth(ctx, f.hh.A); hs[0].Reliable || hs[0].Status != "stale" {
		t.Fatalf("stale port = %+v", hs)
	}
}
