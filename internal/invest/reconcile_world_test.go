package invest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// flexWorld simulates IBKR for one query: one statement per account and day the account exists,
// with that day's trades and open positions, for whatever range is asked for.
type flexWorld struct {
	accounts []worldAccount
}

type worldAccount struct {
	ref    string
	opened time.Time // first day with a statement
	// holdings is the SAP position at the end of each day (the last change on or before it).
	holdings []worldLevel
	buys     []worldLevel // SAP bought on a day (a trade in the statement)
}

type worldLevel struct {
	day string
	qty string
}

func (a worldAccount) at(on time.Time) string {
	q := "0"
	for _, h := range a.holdings {
		if !day(h.day).After(on) {
			q = h.qty
		}
	}
	return q
}

func (w flexWorld) respond(r FlexRange) ([]byte, error) {
	var stmts []FlexStatement
	for on := r.From; !on.After(r.To); on = addDays(on, 1) {
		ds := on.Format("20060102")
		for _, a := range w.accounts {
			if on.Before(a.opened) {
				continue
			}
			// What plugins/ibkr reads from a statement with that day's SAP trades and its SAP
			// position (an empty OpenPositions section when it holds none).
			st := FlexStatement{AccountRef: a.ref, From: on, To: on,
				Instruments: map[string]InstrumentInfo{isinSAP: {ISIN: isinSAP, Symbol: "SAP", Name: "SAP SE", Currency: "EUR",
					Kind: InstrumentStock}},
				Holdings: &HoldingSnapshot{Day: on, Positions: map[string]HeldPosition{}}}
			for i, b := range a.buys {
				if day(b.day).Equal(on) {
					amount := d(b.qty).Mul(d("90")).Neg()
					st.Events = append(st.Events, FlexEvent{At: ds + ";153000", Event: NewEvent{ISIN: isinSAP, Kind: KindBuy,
						TradeDate: on, Quantity: d(b.qty), Price: d("90"), Currency: "EUR", Amount: amount, FXRate: d("1"),
						AmountEUR: amount.Round(2), Description: "SAP SE", SourceID: fmt.Sprintf("trade:8%s%d", ds, i)}})
					st.Trades.Read++
				}
			}
			if q := a.at(on); q != "0" {
				st.Holdings.Positions[isinSAP] = HeldPosition{ISIN: isinSAP, Quantity: d(q), Currency: "EUR", FX: d("1"),
					MarkPrice: d("100"), CostMoney: d(q).Mul(d("90")), OpenDate: day("2024-02-01"), Description: "SAP SE"}
				st.Prices = append(st.Prices, NewPrice{ISIN: isinSAP, AsOf: on, PriceEUR: d("100")})
				st.Positions++
			}
			stmts = append(stmts, st)
		}
	}
	if len(stmts) == 0 {
		return notAvailable()
	}
	return json.Marshal(stmts)
}

// sapEvents lists an account's SAP events as "kind date qty linked", oldest first.
func sapEvents(evs []Event) []string {
	evs = slices.Clone(evs)
	slices.SortStableFunc(evs, func(a, b Event) int { return a.TradeDate.Compare(b.TradeDate) })
	var out []string
	for _, e := range evs {
		if e.Instrument == nil || e.Instrument.ISIN != isinSAP {
			continue
		}
		out = append(out, fmt.Sprintf("%s %s %s %v", e.Kind, e.TradeDate.Format(time.DateOnly), e.Quantity, e.Internal()))
	}
	return out
}

// Moving history_start earlier imports the purchase behind the transfer that stood in for it; the
// move to the sibling account found before keeps its date and its link, and the receiving side now
// inherits the real purchase.
func TestIBKRHistoryStartEarlierKeepsInternalMove(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	world := flexWorld{accounts: []worldAccount{
		{ref: refA, opened: day("2024-01-01"), holdings: []worldLevel{{"2024-02-01", "10"}, {"2025-06-10", "4"}},
			buys: []worldLevel{{"2024-02-01", "10"}}},
		{ref: refB, opened: day("2024-01-01"), holdings: []worldLevel{{"2025-06-10", "6"}}},
	}}
	f.flex.respond = world.respond
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard) // history from 2025-01-01
	if _, err := jobstest.Run(t, f.db, w, f.connectIBKR(t, a), nil); err != nil {
		t.Fatal(err)
	}
	v := f.accountsOf(t, a, ListMine)
	if got := strings.Join(sapEvents(v[refA].events), ", "); got != "transfer_in 2024-02-01 10 false, transfer_out 2025-06-10 6 true" {
		t.Fatalf("A after the first sync: %s", got)
	}
	if got := strings.Join(sapEvents(v[refB].events), ", "); got != "transfer_in 2025-06-10 6 true" {
		t.Fatalf("B after the first sync: %s", got)
	}

	w.WithHistoryStart(identport.Fixed(day("2024-01-01")))
	if _, err := jobstest.Run(t, f.db, w, f.manualSync(t, a), nil); err != nil {
		t.Fatal(err)
	}
	v = f.accountsOf(t, a, ListMine)
	if got := strings.Join(sapEvents(v[refA].events), ", "); got != "buy 2024-02-01 10 false, transfer_out 2025-06-10 6 true" {
		t.Fatalf("A after the gap: %s", got)
	}
	in := findEvent(t, v[refB].events, KindTransferIn, isinSAP)
	if !in.Internal() || !in.TradeDate.Equal(day("2025-06-10")) || len(in.Lots) != 1 || !in.Lots[0].Inherited() ||
		!in.Lots[0].AcquiredOn.Equal(day("2024-02-01")) || in.Lots[0].OriginKind != KindBuy || !in.Lots[0].CostEUR.Equal(d("540")) {
		t.Fatalf("B transfer after the gap = %+v", in)
	}
	for ref, want := range map[string]string{refA: "4", refB: "6"} {
		if q := v[ref].positions[isinSAP].Quantity; !q.Equal(d(want)) {
			t.Errorf("%s holds %s, want %s", ref, q, want)
		}
	}
}

// An account the query starts returning on the day units move into it (opened for the move): its
// first statement already shows them, so they arrived then, not at IBKR's carried-over open date,
// and the move is linked to the sending account's transfer out.
func TestIBKRMoveIntoNewlyOpenedAccountIsLinked(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	world := flexWorld{accounts: []worldAccount{
		{ref: refA, opened: day("2024-01-01"), holdings: []worldLevel{{"2024-02-01", "10"}, {"2026-06-10", "4"}}},
		{ref: refB, opened: day("2026-06-10"), holdings: []worldLevel{{"2026-06-10", "6"}}},
	}}
	f.flex.respond = world.respond
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	// First sync before B exists, then B appears in the query.
	f.clock.Set(time.Date(2026, 6, 5, 9, 0, 0, 0, time.UTC))
	if _, err := jobstest.Run(t, f.db, w, f.connectIBKR(t, a), nil); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(t0)
	args := f.manualSync(t, a)
	for range 3 { // the run notices the new account, snoozes and starts over from history_start
		if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
			t.Fatal(err)
		}
		if f.syncState(t, a, args.ImportID).run.Status == ImportDone {
			break
		}
	}
	v := f.accountsOf(t, a, ListMine)
	if got := strings.Join(sapEvents(v[refA].events), ", "); got != "transfer_in 2024-02-01 10 false, transfer_out 2026-06-10 6 true" {
		t.Fatalf("A: %s", got)
	}
	in := findEvent(t, v[refB].events, KindTransferIn, isinSAP)
	if !in.Internal() || in.TradeDate.After(day("2026-06-10")) || in.TradeDate.Before(day("2026-06-05")) ||
		len(in.Lots) != 1 || !in.Lots[0].AcquiredOn.Equal(day("2024-02-01")) {
		t.Fatalf("B transfer = %+v", in)
	}
}

// simulateReconcile runs reconcileStep passes the way reconcile does, feeding booked transfers back
// into the ledger, and returns the booked transfers as "kind date qty".
func simulateReconcile(t *testing.T, snaps []HoldingSnapshot, ledger []Event) []string {
	t.Helper()
	inst := &Instrument{ISIN: isinSAP}
	dropped := map[string]bool{}
	var booked []string
	for range 32 {
		var existing []reconEvent
		for _, e := range ledger {
			if strings.HasPrefix(e.SourceID, reconSourcePrefix) {
				q := e.Quantity
				if e.Kind == KindTransferOut {
					q = q.Neg()
				}
				existing = append(existing, reconEvent{id: e.ID, isin: isinSAP, qty: q, day: e.TradeDate, tag: reconTag(e.SourceID)})
			}
		}
		ins, del := reconcileStep(snaps, ledgerNet(ledger), existing, dropped, false)
		if len(ins)+len(del) == 0 {
			return booked
		}
		if len(del) > 0 {
			t.Fatalf("unexpected drop %v", del)
		}
		for _, e := range ins {
			ledger = append(ledger, Event{ID: uuid.New(), Kind: e.Kind, TradeDate: e.TradeDate, Quantity: e.Quantity,
				Instrument: inst, Source: SourceIBKR, SourceID: e.SourceID})
			booked = append(booked, fmt.Sprintf("%s %s %s", e.Kind, e.TradeDate.Format(time.DateOnly), e.Quantity))
		}
		// Ledger order is (trade_date, seq): keep it.
		for i := 1; i < len(ledger); i++ {
			for j := i; j > 0 && ledger[j].TradeDate.Before(ledger[j-1].TradeDate); j-- {
				ledger[j], ledger[j-1] = ledger[j-1], ledger[j]
			}
		}
	}
	t.Fatal("reconciliation did not settle")
	return nil
}

func sapSnaps(levels ...string) []HoldingSnapshot {
	var out []HoldingSnapshot
	for _, l := range levels {
		dayStr, qty, _ := strings.Cut(l, "=")
		sn := snap(dayStr)
		if qty != "0" {
			sn = snap(dayStr, HeldPosition{ISIN: isinSAP, Quantity: d(qty), Currency: "EUR", FX: d("1"), MarkPrice: d("100"),
				CostMoney: d(qty).Mul(d("90")), OpenDate: day("2024-02-01")})
		}
		out = append(out, sn)
	}
	return out
}

// Several changes inside the fetched days (a first backfill): the holding from before the range
// keeps its open date and every later change is booked where it happened.
func TestReconcileEveryLevel(t *testing.T) {
	t.Run("held before, external in, then a move out", func(t *testing.T) {
		got := simulateReconcile(t, sapSnaps("2026-03-02=10", "2026-03-03=15", "2026-03-04=15", "2026-03-05=9"), nil)
		want := "transfer_in 2024-02-01 10, transfer_in 2026-03-03 5, transfer_out 2026-03-05 6"
		if strings.Join(got, ", ") != want {
			t.Fatalf("booked %v, want %s", got, want)
		}
	})
	t.Run("a move in two chunks, both sides", func(t *testing.T) {
		a := simulateReconcile(t, sapSnaps("2026-03-02=10", "2026-03-03=8", "2026-03-04=8", "2026-03-05=5"), nil)
		if want := "transfer_in 2024-02-01 10, transfer_out 2026-03-03 2, transfer_out 2026-03-05 3"; strings.Join(a, ", ") != want {
			t.Fatalf("A booked %v, want %s", a, want)
		}
		b := simulateReconcile(t, sapSnaps("2026-03-02=0", "2026-03-03=2", "2026-03-04=2", "2026-03-05=5"), nil)
		if want := "transfer_in 2026-03-03 2, transfer_in 2026-03-05 3"; strings.Join(b, ", ") != want {
			t.Fatalf("B booked %v, want %s", b, want)
		}
	})
	t.Run("units arrive and partly leave in one span: settles", func(t *testing.T) {
		inst := &Instrument{ISIN: isinSAP}
		sell := Event{ID: uuid.New(), Kind: KindSell, TradeDate: day("2026-03-05"), Quantity: d("1"), Instrument: inst}
		got := simulateReconcile(t, sapSnaps("2026-03-02=0", "2026-03-03=0", "2026-03-04=0", "2026-03-05=5"), []Event{sell})
		if want := "transfer_in 2026-03-04 6"; strings.Join(got, ", ") != want {
			t.Fatalf("booked %v, want %s", got, want)
		}
	})
	t.Run("a move over a weekend year end: both sides on the same day", func(t *testing.T) {
		a := simulateReconcile(t, sapSnaps("2026-12-28=10", "2026-12-29=10", "2027-01-02=4"), nil)
		b := simulateReconcile(t, sapSnaps("2026-12-28=0", "2026-12-29=0", "2027-01-02=6"), nil)
		if a[len(a)-1] != "transfer_out 2026-12-30 6" || b[0] != "transfer_in 2026-12-30 6" {
			t.Fatalf("A %v B %v", a, b)
		}
	})
	t.Run("history now explains the opening transfer; the move keeps its date", func(t *testing.T) {
		inst := &Instrument{ISIN: isinSAP}
		open := Event{ID: uuid.New(), Kind: KindTransferIn, TradeDate: day("2024-12-31"), Quantity: d("10"), Instrument: inst,
			Source: SourceIBKR, SourceID: reconSourcePrefix + isinSAP + ":20241231:10:open"}
		move := Event{ID: uuid.New(), Kind: KindTransferOut, TradeDate: day("2025-06-10"), Quantity: d("6"), Instrument: inst,
			Source: SourceIBKR, SourceID: reconSourcePrefix + isinSAP + ":20250610:-6:chg"}
		buy := Event{ID: uuid.New(), Kind: KindBuy, TradeDate: day("2024-02-01"), Quantity: d("10"), Instrument: inst}
		ledger := []Event{buy, open, move}
		// The gap run's snapshots: 2024 and the last days, nothing in between.
		snaps := sapSnaps("2024-01-31=0", "2024-02-01=10", "2024-12-30=10", "2026-11-18=4", "2026-11-19=4")
		var existing []reconEvent
		for _, e := range []Event{open, move} {
			q := e.Quantity
			if e.Kind == KindTransferOut {
				q = q.Neg()
			}
			existing = append(existing, reconEvent{id: e.ID, isin: isinSAP, qty: q, day: e.TradeDate, tag: reconTag(e.SourceID)})
		}
		ins, del := reconcileStep(snaps, ledgerNet(ledger), existing, map[string]bool{}, false)
		if len(ins) != 0 || len(del) != 1 || del[0] != open.ID {
			t.Fatalf("ins=%+v del=%v", ins, del)
		}
		if got := simulateReconcile(t, snaps, []Event{buy, move}); len(got) != 0 {
			t.Fatalf("after the drop: %v", got)
		}
	})
	t.Run("a new account's first day: dated then, not at the open date", func(t *testing.T) {
		snaps := sapSnaps("2026-06-10=6", "2026-06-11=6")
		ins, _ := reconcileStep(snaps, nil, nil, map[string]bool{}, true)
		if len(ins) != 1 || !ins[0].TradeDate.Equal(day("2026-06-09")) {
			t.Fatalf("ins = %+v", ins)
		}
		ins, _ = reconcileStep(snaps, nil, nil, map[string]bool{}, false)
		if len(ins) != 1 || !ins[0].TradeDate.Equal(day("2024-02-01")) {
			t.Fatalf("without late start: %+v", ins)
		}
	})
}

// One person's accounts at the same foreign broker are one KAP entry even when only one of them is
// shared (a loss in one offsets a gain in the other; the entry is private then). Accounts filed as
// "other" may be different brokers and stay apart.
func TestMergeForeignBrokers(t *testing.T) {
	owner := uuid.New()
	acct := func(broker string, vis scope.Visibility, gains, losses string) port.AccountIncome {
		return port.AccountIncome{AccountID: uuid.New(), OwnerID: owner, Visibility: vis, Broker: broker,
			Label: broker + " " + string(vis), Lines: port.Lines{StockGains: d(gains), StockLosses: d(losses)}}
	}
	out := mergeForeignBrokers([]port.AccountIncome{
		acct("ibkr", scope.Household, "1000", "0"), acct("ibkr", scope.Private, "0", "1000"),
		acct("other", scope.Private, "10", "0"), acct("other", scope.Private, "20", "0"),
	})
	if len(out) != 3 {
		t.Fatalf("entries = %+v", out)
	}
	if ib := out[0]; len(ib.Accounts()) != 2 || ib.Visibility != scope.Private || !ib.NetKAP().IsZero() {
		t.Errorf("ibkr entry = %+v net %s", ib, ib.NetKAP())
	}
	if out[1].Broker != "other" || out[2].Broker != "other" || len(out[1].Accounts()) != 1 {
		t.Errorf("other entries = %+v", out[1:])
	}
}
