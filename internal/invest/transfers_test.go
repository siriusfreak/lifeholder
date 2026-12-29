package invest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dp(s string) *decimal.Decimal {
	v := d(s)
	return &v
}

func knownLot(day, qty, costEUR string) TransferLot {
	return TransferLot{AcquiredOn: dayDate(day), Quantity: d(qty), CostKnown: true, CostEUR: d(costEUR), Currency: "EUR", FXRate: d("1")}
}

func dayDate(s string) time.Time { return day(s) }

func TestLedgerTransferLotsFIFOByOriginalDate(t *testing.T) {
	tr := ev(KindTransferIn, stockX, "2026-09-22", "15", "3000", "") // the broker's guess: 200 / unit
	tr.Lots = []TransferLot{knownLot("2024-02-01", "5", "600"), knownLot("2020-05-01", "10", "500")}
	evs := []Event{
		ev(KindBuy, stockX, "2026-01-10", "10", "-1000", ""), // 100 / unit, bought here
		tr,
		ev(KindSell, stockX, "2026-10-01", "12", "1800", ""), // 150 / unit
	}
	l := Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	y := l.Year(2026)
	// FIFO by original acquisition date: the 2020 lot (10 × 50), then 2 of the 2024 lot (× 120).
	eqDec(t, "stock gains", y.StockGains, "1060") // 1800 − 500 − 240
	if len(y.Warnings()) != 0 {
		t.Errorf("warnings = %v", y.Warnings())
	}
	ps := l.Positions()
	if len(ps) != 1 {
		t.Fatalf("positions = %+v", ps)
	}
	eqDec(t, "qty", ps[0].Quantity, "13")
	eqDec(t, "cost", ps[0].CostEUR, "1360") // 3 × 120 + 10 × 100
	lots := ps[0].Lots
	if len(lots) != 2 || !lots[0].Acquired.Equal(day("2024-02-01")) || lots[0].Received == nil ||
		!lots[0].Received.Equal(day("2026-09-22")) || lots[0].CostSource != CostUser || lots[0].Kind != KindTransferIn ||
		!lots[1].Acquired.Equal(day("2026-01-10")) || lots[1].CostSource != CostTrade || lots[1].Received != nil {
		t.Fatalf("lots = %+v", lots)
	}
	eqDec(t, "lot 0 qty", lots[0].Quantity, "3")
	eqDec(t, "lot 0 cost", lots[0].CostEUR, "360")
	eqDec(t, "lot 1 cost", lots[1].CostEUR, "1000")

	// Without lots the transfer is one lot at the broker's cost, acquired on the transfer date:
	// the buy goes first and the result differs.
	tr.Lots = nil
	evs[1] = tr
	l = Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	eqDec(t, "gains without lots", l.Year(2026).StockGains, "400") // 1800 − 10 × 100 − 2 × 200
}

func TestLedgerTransferLotsUnknownCostAndFractions(t *testing.T) {
	tr := ev(KindTransferIn, stockU, "2026-09-23", "10.3928", "1000", "")
	unknown := TransferLot{AcquiredOn: day("2022-03-01"), Quantity: d("0.3928"), Currency: "EUR", FXRate: d("1")}
	tr.Lots = []TransferLot{knownLot("2021-01-04", "10", "400"), unknown}
	evs := []Event{tr, ev(KindSell, stockU, "2026-10-15", "10.2", "1020", "")} // 100 / unit
	l := Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	y := l.Year(2026)
	// 10 units of known cost: 1000 − 400; the 0.2 units of unknown cost book nothing.
	eqDec(t, "stock gains", y.StockGains, "600")
	if !slices.Contains(y.Warnings(), "missing_cost:"+stockU.ISIN) {
		t.Errorf("warnings = %v", y.Warnings())
	}
	ps := l.Positions()
	if len(ps) != 1 || len(ps[0].Lots) != 1 {
		t.Fatalf("positions = %+v", ps)
	}
	eqDec(t, "left", ps[0].Quantity, "0.1928")
	if ps[0].Lots[0].CostSource != CostUnknown || !ps[0].Lots[0].CostEUR.IsZero() {
		t.Errorf("lot = %+v", ps[0].Lots[0])
	}
}

func TestLedgerTransferLotsFundVP(t *testing.T) {
	// A fund lot bought years before it arrived counts a full year for the Vorabpauschale of the
	// year it arrived in (the acquisition-year reduction applies to the original purchase only).
	tr := ev(KindTransferIn, etfW, "2025-06-10", "10", "1000", "")
	tr.Lots = []TransferLot{knownLot("2019-03-01", "10", "800")}
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2024-12-31"), PriceEUR: d("100")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2025-12-31"), PriceEUR: d("110")})
	l := Replay(foreign, []Event{tr}, prices, day("2026-11-20"))
	vp := l.Year(2026).VP
	if len(vp) != 1 {
		t.Fatalf("vp = %+v", vp)
	}
	perUnit := VorabpauschalePerUnit(d("100"), d("110"), decimal.Zero, vp[0].Basiszins)
	eqDec(t, "vp", vp[0].Amount, perUnit.Mul(d("10")).Round(2).String())
}

func TestBuildLotsValidation(t *testing.T) {
	ten := d("10")
	rules := lotRules{quantity: &ten, received: day("2026-09-22"), today: day("2026-11-20"), currencies: map[string]bool{"USD": true}}
	ok := LotInput{AcquiredOn: day("2020-01-02"), Quantity: d("4"), Price: dp("50")}
	tests := []struct {
		name string
		in   []LotInput
		want error
	}{
		{"sum too small", []LotInput{ok}, ErrLotsQuantity},
		{"sum too large", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("7"), Total: dp("700")}}, ErrLotsQuantity},
		{"negative quantity", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("-6"), Total: dp("700")}}, ErrInvalid},
		{"nine decimals", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("5.999999999"), Total: dp("7")}}, ErrInvalid},
		{"future date", []LotInput{ok, {AcquiredOn: day("2026-12-01"), Quantity: d("6"), Total: dp("700")}}, ErrInvalid},
		{"after the transfer", []LotInput{ok, {AcquiredOn: day("2026-10-01"), Quantity: d("6"), Total: dp("700")}}, ErrInvalid},
		{"negative price", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), Price: dp("-1")}}, ErrInvalid},
		{"price and total", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), Price: dp("1"), Total: dp("6")}}, ErrInvalid},
		{"no amount", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6")}}, ErrInvalid},
		{"negative fees", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), Total: dp("6"), Fees: dp("-1")}}, ErrInvalid},
		{"foreign without rate", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), Total: dp("6"), Currency: "USD"}}, ErrInvalid},
		{"other currency", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), Total: dp("6"), Currency: "GBP", FXRate: dp("1.1")}}, ErrInvalid},
		{"unknown with amount", []LotInput{ok, {AcquiredOn: day("2021-01-02"), Quantity: d("6"), UnknownCost: true, Price: dp("1")}}, ErrInvalid},
		{"no lots", nil, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := buildLots(tc.in, rules); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	lots, sum, err := buildLots([]LotInput{
		{AcquiredOn: day("2020-01-02"), Quantity: d("4"), Price: dp("50"), Fees: dp("1.5"), Note: "  comdirect "},
		{AcquiredOn: day("2021-01-02"), Quantity: d("3"), Total: dp("300"), Currency: "usd", FXRate: dp("0.9")},
		{AcquiredOn: day("2022-01-02"), Quantity: d("2.5"), Total: dp("250"), Currency: "USD", CostEUR: dp("230")},
		{AcquiredOn: day("2023-01-02"), Quantity: d("0.5"), UnknownCost: true},
	}, rules)
	if err != nil {
		t.Fatal(err)
	}
	eqDec(t, "sum", sum, "10")
	eqDec(t, "eur lot", lots[0].CostEUR, "201.5")
	eqDec(t, "usd lot by rate", lots[1].CostEUR, "270")
	eqDec(t, "usd lot by EUR total", lots[2].CostEUR, "230")
	eqDec(t, "derived rate", lots[2].FXRate, "0.92")
	if lots[0].Note != "comdirect" || lots[1].Currency != "USD" || lots[3].CostKnown || !lots[0].CostKnown {
		t.Errorf("lots = %+v", lots)
	}
	eqDec(t, "known cost", lotsCostEUR(lots), "701.5")
}

// sap_two_days (testdata/flex): 10 SAP on 1 March without any trade in the history, 4 sold on 2 March;
// sap_later: two more SAP units appear later without a trade.

// transfersOf lists the caller's transfer_in events, oldest first.
func (f *fixture) transfersOf(t *testing.T, s scope.Scope) []Event {
	t.Helper()
	var out []Event
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM broker_events WHERE owner_id = lh_user_id() AND kind = 'transfer_in' ORDER BY trade_date, seq`)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			e, err := getEvent(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) realized(t *testing.T, s scope.Scope, year int) (decimal.Decimal, []string) {
	t.Helper()
	rep, err := f.svc.Income(ctx, s, ListMine, year)
	if err != nil || len(rep.Accounts) != 1 {
		t.Fatalf("income = %+v %v", rep, err)
	}
	return rep.Accounts[0].Realized, rep.Accounts[0].Income.Warnings
}

func countRows(t *testing.T, f *fixture, s scope.Scope, q string) int {
	t.Helper()
	var n int
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestTransferLotsSurviveSyncs(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	body := flexFixture(t, "sap_two_days")
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2026-01-01")) {
			return notAvailable()
		}
		return body, nil
	}
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, f.connectIBKR(t, a), nil); err != nil {
		t.Fatal(err)
	}
	trs := f.transfersOf(t, a)
	if len(trs) != 1 || !trs[0].Quantity.Equal(d("10")) || len(trs[0].Lots) != 0 {
		t.Fatalf("transfers = %+v", trs)
	}
	tr := trs[0]
	got, _ := f.realized(t, a, 2026)
	eqDec(t, "realized at IBKR's cost", got, "40")

	// The spouse can neither see nor describe the owner's private transfer.
	if _, err := f.svc.Transfer(ctx, b, tr.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads the transfer: %v", err)
	}
	lots := []LotInput{
		{AcquiredOn: day("2019-01-02"), Quantity: d("6"), Total: dp("300"), Note: "comdirect"},
		{AcquiredOn: day("2021-06-01"), Quantity: d("4"), Price: dp("120"), Fees: dp("20")},
	}
	if _, err := f.svc.SetTransferLots(ctx, b, tr.ID, lots); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse sets lots: %v", err)
	}
	if _, err := f.svc.SetTransferLots(ctx, a, tr.ID, lots[:1]); !errors.Is(err, ErrLotsQuantity) {
		t.Errorf("sum mismatch: %v", err)
	}
	bad := []LotInput{lots[0], {AcquiredOn: day("2023-01-06"), Quantity: d("4"), Total: dp("1")}}
	if _, err := f.svc.SetTransferLots(ctx, a, tr.ID, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("lot bought after the transfer date (%s): %v", tr.TradeDate.Format(time.DateOnly), err)
	}
	out, err := f.svc.SetTransferLots(ctx, a, tr.ID, lots)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Lots) != 2 || !out.Lots[1].CostEUR.Equal(d("500")) || out.Lots[0].Note != "comdirect" {
		t.Fatalf("lots = %+v", out.Lots)
	}
	// 440 − 4 × 50 from the oldest (2019) lot.
	got, _ = f.realized(t, a, 2026)
	eqDec(t, "realized at the lots' cost", got, "240")
	ps, err := f.svc.Positions(ctx, a, ListMine, nil)
	if err != nil || len(ps) != 1 {
		t.Fatalf("positions = %+v %v", ps, err)
	}
	eqDec(t, "cost of the 6 left", ps[0].CostEUR, "600")
	if pl := ps[0].Lots; len(pl) != 2 || !pl[0].Acquired.Equal(day("2019-01-02")) || !pl[0].Quantity.Equal(d("2")) ||
		!pl[1].Acquired.Equal(day("2021-06-01")) || pl[0].Received == nil || !pl[0].Received.Equal(tr.TradeDate) {
		t.Fatalf("open lots = %+v", pl)
	}
	if n := countRows(t, f, b, `SELECT count(*) FROM broker_transfer_lots`); n != 0 {
		t.Errorf("spouse sees %d lots", n)
	}

	// Re-syncing the same window and loading the whole history again keep the lots and book
	// nothing new for the units they explain.
	checkKept := func(step string, transfers int) {
		t.Helper()
		trs := f.transfersOf(t, a)
		if len(trs) != transfers || trs[0].ID != tr.ID || len(trs[0].Lots) != 2 || !trs[0].Lots[1].CostEUR.Equal(d("500")) {
			t.Fatalf("%s: transfers = %+v", step, trs)
		}
		if got, _ := f.realized(t, a, 2026); !got.Equal(d("240")) {
			t.Errorf("%s: realized = %s", step, got)
		}
	}
	if _, err := jobstest.Run(t, f.db, w, f.manualSync(t, a), nil); err != nil {
		t.Fatal(err)
	}
	checkKept("re-sync", 1)
	conn, err := f.svc.IBKR(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.BackfillIBKR(ctx, a, conn.ID); err != nil {
		t.Fatal(err)
	}
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	if _, err := jobstest.Run(t, f.db, w, syncs[len(syncs)-1], nil); err != nil {
		t.Fatal(err)
	}
	checkKept("full history", 1)
	// The reconciler cannot delete a transfer with lots, not even by mistake.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error { return deleteEvents(ctx, tx, []uuid.UUID{tr.ID}) }); err == nil {
		t.Error("a transfer with lots was deleted")
	}

	// IBKR later holds 2 more units: only the difference is booked; the lots stay as they are.
	body = flexFixture(t, "sap_two_days", "sap_later")
	if _, err := jobstest.Run(t, f.db, w, f.manualSync(t, a), nil); err != nil {
		t.Fatal(err)
	}
	trs = f.transfersOf(t, a)
	if len(trs) != 2 || trs[0].ID != tr.ID || len(trs[0].Lots) != 2 || !trs[1].Quantity.Equal(d("2")) {
		t.Fatalf("after the position grew: %+v", trs)
	}
	st := f.syncState(t, a, uuid.Nil)
	if !st.positions["DE0007164600"].Equal(d("8")) {
		t.Errorf("positions = %+v", st.positions)
	}

	// Deleting the lots falls back to IBKR's cost.
	deleted, err := f.svc.DeleteTransferLots(ctx, a, tr.ID)
	if err != nil || deleted {
		t.Fatalf("delete lots = %v %v", deleted, err)
	}
	if got, _ := f.realized(t, a, 2026); !got.Equal(d("40")) {
		t.Errorf("realized after deleting the lots = %s", got)
	}
	if trs := f.transfersOf(t, a); len(trs) != 2 || len(trs[0].Lots) != 0 {
		t.Errorf("after delete: %+v", trs)
	}
}

func TestManualTransfer(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	acct, _, err := f.svc.CreateAccount(ctx, a, CreateAccountInput{Broker: BrokerOther, AccountRef: "comdirect", Label: "Depot"})
	if err != nil {
		t.Fatal(err)
	}
	in := TransferInput{AccountID: acct.ID, ISIN: "us45841n1072", Name: "Interactive Brokers Group", ReceivedOn: day("2026-09-23"),
		From: "comdirect", Lots: []LotInput{
			{AcquiredOn: day("2022-01-03"), Quantity: d("10"), Price: dp("150"), Fees: dp("1"), Currency: "USD", FXRate: dp("0.9")},
			{AcquiredOn: day("2023-05-02"), Quantity: d("0.3928"), UnknownCost: true},
		}}
	if _, err := f.svc.CreateTransfer(ctx, b, in); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse books into a private account: %v", err)
	}
	future := in
	future.ReceivedOn = day("2026-12-01")
	if _, err := f.svc.CreateTransfer(ctx, a, future); !errors.Is(err, ErrInvalid) {
		t.Errorf("future transfer: %v", err)
	}
	e, err := f.svc.CreateTransfer(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if !e.IsManualTransfer() || !e.Quantity.Equal(d("10.3928")) || !e.AmountEUR.Equal(d("1350.90")) || len(e.Lots) != 2 ||
		e.Instrument.ISIN != "US45841N1072" || e.Description != "Transfer from another broker: comdirect" {
		t.Fatalf("transfer = %+v", e)
	}
	ps, err := f.svc.Positions(ctx, a, ListMine, nil)
	if err != nil || len(ps) != 1 || !ps[0].Quantity.Equal(d("10.3928")) || !ps[0].CostEUR.Equal(d("1350.90")) || len(ps[0].Lots) != 2 ||
		!ps[0].UnknownCostQty.Equal(d("0.3928")) {
		t.Fatalf("positions = %+v %v", ps, err)
	}
	if _, err := f.svc.Transfer(ctx, b, e.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads a private transfer: %v", err)
	}
	// Editing a manual transfer may change its quantity.
	e2, err := f.svc.SetTransferLots(ctx, a, e.ID, in.Lots[:1])
	if err != nil || !e2.Quantity.Equal(d("10")) || len(e2.Lots) != 1 {
		t.Fatalf("edit = %+v %v", e2, err)
	}

	// Shared: the spouse sees the transfer and its lots, read-only.
	hh := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, a, acct.ID, AccountPatch{Visibility: &hh}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Transfer(ctx, b, e.ID); err != nil || len(got.Lots) != 1 {
		t.Errorf("spouse reads the shared transfer: %+v %v", got, err)
	}
	if _, err := f.svc.SetTransferLots(ctx, b, e.ID, in.Lots[:1]); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse edits: %v", err)
	}
	if _, err := f.svc.DeleteTransferLots(ctx, b, e.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse deletes: %v", err)
	}
	if count(f.eventKinds(t, a), KindTransferUpdated) != 2 {
		t.Errorf("events = %v", f.eventKinds(t, a))
	}

	// Deleting the lots of a manual transfer deletes it.
	deleted, err := f.svc.DeleteTransferLots(ctx, a, e.ID)
	if err != nil || !deleted {
		t.Fatalf("delete = %v %v", deleted, err)
	}
	if ps, _ := f.svc.Positions(ctx, a, ListMine, nil); len(ps) != 0 {
		t.Errorf("positions after delete = %+v", ps)
	}
	if _, err := f.svc.Transfer(ctx, a, e.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("transfer after delete: %v", err)
	}
}

// A plan's vest is booked as a transfer_in at the value taxed as wage: its lot says «vest», not
// «the broker's price», so the positions page does not ask for a purchase price it already has.
func TestLedgerVestLotCostSource(t *testing.T) {
	vest := ev(KindTransferIn, stockX, "2026-05-31", "40", "4000", "")
	vest.SourceID = VestSourcePrefix + "example-1"
	plain := ev(KindTransferIn, stockX, "2026-07-15", "5", "600", "")
	l := Replay(foreign, []Event{vest, plain}, PriceBook{}, day("2026-11-20"))
	ps := l.Positions()
	if len(ps) != 1 || len(ps[0].Lots) != 2 {
		t.Fatalf("positions = %+v", ps)
	}
	if ps[0].Lots[0].CostSource != CostVest || ps[0].Lots[1].CostSource != CostBroker {
		t.Errorf("lot sources = %q, %q", ps[0].Lots[0].CostSource, ps[0].Lots[1].CostSource)
	}
	eqDec(t, "cost", ps[0].CostEUR, "4600")
}
