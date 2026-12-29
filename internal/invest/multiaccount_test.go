package invest

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Two IBKR accounts of one person (testdata/flex/multi.json): U1000001 sends 6 SAP to U2000002 on 03-04,
// U2000002 sells 1 SAP on 03-05 and receives 5 MSFT from another broker.
const (
	refA, refB = "U1000001", "U2000002"
	isinSAP    = "DE0007164600"
	isinAAPL   = "US0378331005"
	isinMSFT   = "US5949181045"
)

// onlyAccounts keeps the statements of the given accounts (a query that covers fewer accounts).
func onlyAccounts(t *testing.T, data []byte, refs ...string) []byte {
	t.Helper()
	sts, err := jsonFeed(data)
	if err != nil {
		t.Fatal(err)
	}
	var out []FlexStatement
	for _, st := range sts {
		if slices.Contains(refs, st.AccountRef) {
			out = append(out, st)
		}
	}
	return flexResponse(t, out...)
}

// multiRespond answers ranges before March 2026 with "not available" and later ones with body.
func multiRespond(body []byte) func(FlexRange) ([]byte, error) {
	return func(r FlexRange) ([]byte, error) {
		if r.To.Before(day("2026-03-01")) {
			return notAvailable()
		}
		return body, nil
	}
}

type acctView struct {
	acct      Account
	positions map[string]Position
	events    []Event
}

// accountsOf returns the caller's (or visible) IBKR accounts by number with positions and events.
func (f *fixture) accountsOf(t *testing.T, s scope.Scope, ls ListScope) map[string]acctView {
	t.Helper()
	accts, err := f.svc.ListAccounts(ctx, s, ls)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]acctView{}
	for _, a := range accts {
		v := acctView{acct: a, positions: map[string]Position{}}
		ps, err := f.svc.Positions(ctx, s, ls, &a.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ps {
			v.positions[p.Instrument.ISIN] = p
		}
		id := a.ID
		page, err := f.svc.Events(ctx, s, EventFilter{Scope: ls, AccountID: &id, Limit: 500})
		if err != nil {
			t.Fatal(err)
		}
		v.events = page.Items
		out[a.AccountRef] = v
	}
	return out
}

func findEvent(t *testing.T, evs []Event, kind EventKind, isin string) Event {
	t.Helper()
	for _, e := range evs {
		if e.Kind == kind && e.Instrument != nil && e.Instrument.ISIN == isin {
			return e
		}
	}
	t.Fatalf("no %s of %s in %+v", kind, isin, evs)
	return Event{}
}

func TestReconcileStepOlderLevelFirst(t *testing.T) {
	p := func(qty string) HeldPosition {
		return HeldPosition{ISIN: isinSAP, Quantity: d(qty), Currency: "EUR", FX: d("1"), MarkPrice: d("100"),
			CostMoney: d(qty).Mul(d("90")), OpenDate: day("2024-02-01")}
	}
	snaps := []HoldingSnapshot{snap("2026-03-02", p("10")), snap("2026-03-03", p("10")), snap("2026-03-04", p("4")),
		snap("2026-03-05", p("4"))}
	// One pass: the 10 units held from before the range, at their open date (not a net 4 on
	// 03-04), then the 6 that left on 03-04.
	ins, _ := reconcileStep(snaps, nil, nil, map[string]bool{}, false)
	if len(ins) != 2 || ins[0].Kind != KindTransferIn || !ins[0].Quantity.Equal(d("10")) || !ins[0].TradeDate.Equal(day("2024-02-01")) ||
		ins[1].Kind != KindTransferOut || !ins[1].Quantity.Equal(d("6")) || !ins[1].TradeDate.Equal(day("2026-03-04")) {
		t.Fatalf("pass 1 = %+v", ins)
	}
	// With the older holding booked: only the 6 that left on 03-04.
	net := netHoldings{isinSAP: {{day: day("2024-02-01"), qty: d("10")}}}
	ins, _ = reconcileStep(snaps, net, nil, map[string]bool{}, false)
	if len(ins) != 1 || ins[0].Kind != KindTransferOut || !ins[0].Quantity.Equal(d("6")) || !ins[0].TradeDate.Equal(day("2026-03-04")) {
		t.Fatalf("pass 2 = %+v", ins)
	}
	// The daily run after a move: the stored transfer from long ago keeps its date (not dropped and
	// re-booked inside the last week); only the move is booked.
	old := []reconEvent{{id: uuid.New(), isin: isinSAP, qty: d("10"), day: day("2024-02-01")}}
	ins, del := reconcileStep(snaps, net, old, map[string]bool{}, false)
	if len(del) != 0 || len(ins) != 1 || ins[0].Kind != KindTransferOut || !ins[0].Quantity.Equal(d("6")) {
		t.Fatalf("daily move: ins=%+v del=%v", ins, del)
	}
}

func TestIBKRMultiAccountInternalTransfer(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	f.flex.respond = multiRespond(flexFixture(t, "multi"))
	args := f.connectIBKR(t, a)
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}

	// Each account its own broker_accounts row and its own reconciled holdings.
	v := f.accountsOf(t, a, ListMine)
	if len(v) != 2 || v[refA].acct.Label != "IBKR "+refA || v[refB].acct.Label != "IBKR "+refB || v[refA].acct.Domestic {
		t.Fatalf("accounts = %+v", v)
	}
	wantPos := map[string]map[string]string{refA: {isinSAP: "4", isinAAPL: "2"}, refB: {isinSAP: "5", isinMSFT: "5"}}
	for ref, want := range wantPos {
		if len(v[ref].positions) != len(want) {
			t.Errorf("%s positions = %+v", ref, v[ref].positions)
		}
		for isin, q := range want {
			if p := v[ref].positions[isin]; !p.Quantity.Equal(d(q)) {
				t.Errorf("%s %s = %s, want %s", ref, isin, p.Quantity, q)
			}
		}
	}

	// The move is an internal transfer: out on A, in on B, linked; the MSFT arrival is not.
	out := findEvent(t, v[refA].events, KindTransferOut, isinSAP)
	in := findEvent(t, v[refB].events, KindTransferIn, isinSAP)
	ext := findEvent(t, v[refB].events, KindTransferIn, isinMSFT)
	if !out.Quantity.Equal(d("6")) || !out.TradeDate.Equal(day("2026-03-04")) || !in.TradeDate.Equal(day("2026-03-04")) {
		t.Fatalf("out = %+v in = %+v", out, in)
	}
	if out.Linked == nil || *out.Linked != in.ID || in.Linked == nil || *in.Linked != out.ID ||
		in.LinkedAccount == nil || *in.LinkedAccount != v[refA].acct.ID || in.LinkedLabel != "IBKR "+refA {
		t.Fatalf("link: out %+v in %+v", out, in)
	}
	if ext.Internal() || ext.Lots != nil {
		t.Errorf("external transfer linked: %+v", ext)
	}
	// B inherits A's lot (from before the range, at IBKR's cost basis): 6 × 90, acquired 2024-02-01.
	tr, err := f.svc.Transfer(ctx, a, in.ID)
	if err != nil || !tr.Internal() || len(tr.Lots) != 1 || !tr.Lots[0].Inherited() || !tr.Lots[0].AcquiredOn.Equal(day("2024-02-01")) ||
		!tr.Lots[0].Quantity.Equal(d("6")) || !tr.Lots[0].CostEUR.Equal(d("540")) || tr.Lots[0].OriginSource != CostBroker {
		t.Fatalf("inherited = %+v %v", tr, err)
	}
	if api := transferAPI(tr, a); api.Editable || !api.Internal || !api.Lots[0].Inherited || api.FromPlan != nil {
		t.Errorf("transfer API = %+v", api)
	}
	if _, err := f.svc.SetTransferLots(ctx, a, in.ID, []LotInput{{AcquiredOn: day("2020-01-01"), Quantity: d("6"), UnknownCost: true}}); !errors.Is(err, ErrInternalTransfer) {
		t.Errorf("edit inherited lots: %v", err)
	}
	if _, err := f.svc.DeleteTransferLots(ctx, a, in.ID); !errors.Is(err, ErrInternalTransfer) {
		t.Errorf("delete inherited lots: %v", err)
	}
	lots := v[refB].positions[isinSAP].Lots
	if len(lots) != 1 || !lots[0].Internal || lots[0].EventID != in.ID || lots[0].SourceEvent == nil ||
		!lots[0].Quantity.Equal(d("5")) || lots[0].CostSource != CostBroker {
		t.Fatalf("B open lots = %+v", lots)
	}
	// No gain on the move; B's sale of 1 uses A's cost: 110 − 1 fee − 90.
	rep, err := f.svc.Income(ctx, a, ListMine, 2026)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Accounts {
		switch r.Account.AccountRef {
		case refA:
			if !r.Realized.IsZero() || len(r.Income.Warnings) != 0 {
				t.Errorf("A: realized %s warnings %v", r.Realized, r.Income.Warnings)
			}
		case refB:
			eqDec(t, "B stock gains", r.Income.Lines.StockGains, "19")
		}
	}

	// Per-account diagnostics; a run over two accounts stays private and belongs to neither.
	st := f.syncState(t, a, args.ImportID)
	det := st.run.Details
	if st.run.AccountID != nil || st.run.Visibility != scope.Private || len(det.Accounts) != 2 ||
		det.Accounts[0].Ref != refA || det.Accounts[0].Statements != 4 || det.Accounts[1].Statements != 4 ||
		det.Accounts[0].Reconciled != 2 || det.Accounts[1].Reconciled != 2 || det.Accounts[0].From != "2026-03-02" ||
		det.Statements != 8 || det.Prices != 8 {
		t.Fatalf("run = %+v details = %+v", st.run, det)
	}
	if strings.Join(st.conn.AccountRefs, ",") != refA+","+refB {
		t.Errorf("connection accounts = %v", st.conn.AccountRefs)
	}

	// The owner describes A's SAP purchases: B's inherited lots follow (FIFO, oldest first).
	aIn := findEvent(t, v[refA].events, KindTransferIn, isinSAP)
	setLots := func(price1 string) {
		t.Helper()
		if _, err := f.svc.SetTransferLots(ctx, a, aIn.ID, []LotInput{
			{AcquiredOn: day("2020-05-04"), Quantity: d("4"), Currency: "EUR", Price: dp(price1), Note: "depot at the old bank"},
			{AcquiredOn: day("2021-06-01"), Quantity: d("6"), Currency: "EUR", Price: dp("95")},
		}); err != nil {
			t.Fatal(err)
		}
	}
	setLots("80")
	tr, _ = f.svc.Transfer(ctx, a, in.ID)
	if len(tr.Lots) != 2 || !tr.Lots[0].AcquiredOn.Equal(day("2020-05-04")) || !tr.Lots[0].CostEUR.Equal(d("320")) ||
		!tr.Lots[1].AcquiredOn.Equal(day("2021-06-01")) || !tr.Lots[1].Quantity.Equal(d("2")) || !tr.Lots[1].CostEUR.Equal(d("190")) ||
		tr.Lots[0].OriginSource != CostUser || tr.Lots[0].OriginEvent == nil || *tr.Lots[0].OriginEvent != aIn.ID {
		t.Fatalf("followed lots = %+v", tr.Lots)
	}
	gains := func() (decimal.Decimal, decimal.Decimal) {
		t.Helper()
		rep, err := f.svc.Income(ctx, a, ListMine, 2026)
		if err != nil {
			t.Fatal(err)
		}
		var ga, gb decimal.Decimal
		for _, r := range rep.Accounts {
			if r.Account.AccountRef == refA {
				ga = r.Income.Lines.StockGains
			} else {
				gb = r.Income.Lines.StockGains
			}
		}
		return ga, gb
	}
	if ga, gb := gains(); !ga.IsZero() || !gb.Equal(d("29")) { // 109 − 80
		t.Errorf("after lots: A %s B %s", ga, gb)
	}
	v = f.accountsOf(t, a, ListMine)
	eqDec(t, "A keeps 4 of the 2021 lot", v[refA].positions[isinSAP].CostEUR, "380")
	setLots("70") // a correction on the sending side reaches the receiving side
	if _, gb := gains(); !gb.Equal(d("39")) {
		t.Errorf("after the edit: B %s", gb)
	}
	// Tax: both IBKR accounts are one foreign broker for the KAP figures, counted once.
	ci, err := f.svc.CapitalIncome(ctx, a, 2026)
	if err != nil || len(ci.Accounts) != 1 || len(ci.Accounts[0].Accounts()) != 2 || ci.Accounts[0].Broker != "ibkr" {
		t.Fatalf("capital income = %+v %v", ci, err)
	}
	eqDec(t, "KAP share gains", ci.Accounts[0].Lines.StockGains, "39")

	// A re-sync changes nothing: no new events, the link and the lots stay.
	before := countRows(t, f, a, `SELECT count(*) FROM broker_events`)
	if _, err := jobstest.Run(t, f.db, w, f.manualSync(t, a), nil); err != nil {
		t.Fatal(err)
	}
	if after := countRows(t, f, a, `SELECT count(*) FROM broker_events`); after != before {
		t.Errorf("events %d → %d", before, after)
	}
	if _, gb := gains(); !gb.Equal(d("39")) {
		t.Errorf("after re-sync: B %s", gb)
	}
	if n := countRows(t, f, a, `SELECT count(*) FROM broker_events WHERE linked_event_id IS NOT NULL`); n != 2 {
		t.Errorf("linked events = %d", n)
	}

	// Privacy: the spouse sees nothing of it.
	if cs, err := f.svc.IBKRConnections(ctx, b); err != nil || len(cs) != 0 {
		t.Errorf("spouse connections = %+v %v", cs, err)
	}
	if n := countRows(t, f, b, `SELECT (SELECT count(*) FROM broker_accounts) + (SELECT count(*) FROM broker_events) +
		(SELECT count(*) FROM broker_transfer_lots) + (SELECT count(*) FROM broker_imports) + (SELECT count(*) FROM ibkr_connections)`); n != 0 {
		t.Errorf("spouse sees %d rows", n)
	}
	// Sharing B shows the spouse B with its lots, but not that they came from the private A.
	hh := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, a, v[refB].acct.ID, AccountPatch{Visibility: &hh}); err != nil {
		t.Fatal(err)
	}
	vb := f.accountsOf(t, b, ListAll)
	if len(vb) != 1 || len(vb[refB].events) == 0 {
		t.Fatalf("spouse view = %+v", vb)
	}
	for _, e := range vb[refB].events {
		if e.Linked != nil || e.LinkedAccount != nil || e.LinkedLabel != "" {
			t.Errorf("spouse sees the link: %+v", e)
		}
	}
	if p := vb[refB].positions[isinSAP]; !p.Quantity.Equal(d("5")) || len(p.Lots) != 2 {
		t.Errorf("spouse position = %+v", p)
	}
	// Nor does the API tell her: no "internal" lot, no origin, none of the sending side's notes.
	for _, l := range openLotsAPI(vb[refB].positions[isinSAP], t0, false) {
		if l.SourceEventId != nil || l.Internal || l.Note != "" || l.Kind != "transfer_in" {
			t.Errorf("spouse lot API = %+v", l)
		}
	}
	if l := openLotsAPI(f.accountsOf(t, a, ListMine)[refB].positions[isinSAP], t0, true); !l[0].Internal || l[0].Note == "" {
		t.Errorf("owner lot API = %+v", l[0])
	}
	if tr, err := f.svc.Transfer(ctx, b, in.ID); err != nil {
		t.Errorf("spouse reads the shared transfer: %v", err)
	} else if api := transferAPI(tr, b); api.Internal || api.Editable || api.Event.InternalTransfer != nil {
		t.Errorf("spouse transfer API = %+v", api)
	} else {
		for _, l := range api.Lots {
			if l.Inherited || l.OriginSource != nil || l.Note != "" {
				t.Errorf("spouse transfer lot = %+v", l)
			}
		}
	}
	ci, _ = f.svc.CapitalIncome(ctx, b, 2026)
	if len(ci.Accounts) != 1 || ci.Accounts[0].AccountID != v[refB].acct.ID {
		t.Errorf("spouse capital income = %+v", ci)
	}
	// The owner now has a shared and a private IBKR account: still one entry for the broker (losses
	// offset across both), private because it includes the private account.
	ci, _ = f.svc.CapitalIncome(ctx, a, 2026)
	if len(ci.Accounts) != 1 || len(ci.Accounts[0].Accounts()) != 2 || ci.Accounts[0].Visibility != scope.Private {
		t.Errorf("owner capital income = %+v", ci)
	}
	if n := countRows(t, f, b, `SELECT count(*) FROM broker_imports`); n != 0 {
		t.Errorf("spouse sees %d runs of a sync over a private account", n)
	}

	// «По годам»: the move between A and B nets to nothing while both are in the list, and counts
	// as an arrival (at the inherited lots' cost: 4 × 70 + 2 × 95) when only B is.
	flow := func(who scope.Scope, ls ListScope) TransferFlow {
		t.Helper()
		rep, err := f.svc.Years(ctx, who, ls)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rep.Rows {
			if r.Year == 2026 {
				return r.Transfers
			}
		}
		t.Fatalf("no 2026 row: %+v", rep.Rows)
		return TransferFlow{}
	}
	external := func(refs ...string) (ins, outs int) {
		for _, ref := range refs {
			for _, e := range v[ref].events {
				if e.Internal() || e.TradeDate.Year() != 2026 || e.Instrument == nil || !e.Quantity.IsPositive() {
					continue
				}
				switch e.Kind {
				case KindTransferIn:
					ins++
				case KindTransferOut:
					outs++
				}
			}
		}
		return ins, outs
	}
	ins, outs := external(refA, refB)
	if mine := flow(a, ListMine); mine.InCount != ins || mine.OutCount != outs {
		t.Errorf("both sides in the list: %+v, want %d in %d out", mine, ins, outs)
	}
	insB, outsB := external(refB)
	hhFlow := flow(a, ListHousehold)
	if hhFlow.InCount != insB+1 || hhFlow.OutCount != outsB {
		t.Errorf("only B in the list: %+v, want %d in %d out", hhFlow, insB+1, outsB)
	}
	if spouse := flow(b, ListAll); !spouse.In.Equal(hhFlow.In) || !spouse.Out.Equal(hhFlow.Out) ||
		spouse.InCount != hhFlow.InCount || spouse.OutCount != hhFlow.OutCount || spouse.Unpriced != hhFlow.Unpriced {
		t.Errorf("spouse %+v, owner's household list %+v", spouse, hhFlow)
	}
}

func TestIBKRNewAccountAppearsLater(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	full := flexFixture(t, "multi")
	f.flex.respond = multiRespond(onlyAccounts(t, full, refA))
	args := f.connectIBKR(t, a)
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	rangesOf(f.flex)
	v := f.accountsOf(t, a, ListMine)
	if len(v) != 1 || !v[refA].positions[isinSAP].Quantity.Equal(d("4")) {
		t.Fatalf("first sync = %+v", v)
	}
	// Units that left A towards an account the query did not cover yet: a plain transfer out.
	if out := findEvent(t, v[refA].events, KindTransferOut, isinSAP); out.Internal() {
		t.Fatalf("out linked to nothing: %+v", out)
	}

	// The query now covers B too: the incremental run notices the new account and starts over.
	f.flex.respond = multiRespond(full)
	args2 := f.manualSync(t, a)
	res, err := jobstest.Run(t, f.db, w, args2, nil)
	if err != nil || res == nil || res.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("result = %+v %v", res, err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2026-11-12..2026-11-19" {
		t.Fatalf("incremental = %v", got)
	}
	st := f.syncState(t, a, args2.ImportID)
	if st.conn.CoveredFrom != nil || st.run.Details.Notice != "new_account" || strings.Join(st.conn.AccountRefs, ",") != refA+","+refB {
		t.Fatalf("after detection: conn %+v run %+v", st.conn, st.run)
	}
	if _, err := jobstest.Run(t, f.db, w, args2, nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2025-01-01..2025-11-19 2025-11-20..2026-11-19" {
		t.Fatalf("backfill for the new account = %v", got)
	}
	v = f.accountsOf(t, a, ListMine)
	if len(v) != 2 || !v[refB].positions[isinSAP].Quantity.Equal(d("5")) || !v[refB].positions[isinMSFT].Quantity.Equal(d("5")) {
		t.Fatalf("after backfill = %+v", v)
	}
	in := findEvent(t, v[refB].events, KindTransferIn, isinSAP)
	if !in.Internal() || len(in.Lots) != 1 || !in.Lots[0].Inherited() {
		t.Fatalf("B transfer = %+v", in)
	}
	st = f.syncState(t, a, args2.ImportID)
	if st.run.Status != ImportDone || st.conn.CoveredFrom == nil || st.run.Details.Notice != "" {
		t.Errorf("final: run %+v conn %+v", st.run, st.conn)
	}
	// The next run is incremental again: no backfill loop.
	if _, err := jobstest.Run(t, f.db, w, f.manualSync(t, a), nil); err != nil {
		t.Fatal(err)
	}
	if got := rangesOf(f.flex); strings.Join(got, " ") != "2026-11-12..2026-11-19" {
		t.Errorf("then = %v", got)
	}
}

func TestIBKRSeveralConnectionsSameAccount(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	full := flexFixture(t, "multi")
	onlyB := onlyAccounts(t, full, refB)
	// Login 1's query covers both accounts; login 2 (another token and query) covers B again.
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if f.flex.qid == "222" {
			return multiRespond(onlyB)(r)
		}
		return multiRespond(full)(r)
	}
	if _, err := f.svc.SetIBKR(ctx, a, "123456789012345678901234", "111"); err != nil {
		t.Fatal(err)
	}
	c2, err := f.svc.AddIBKR(ctx, a, "  Second login ", "223456789012345678901234", "222")
	if err != nil || c2.Label != "Second login" || c2.QueryID != "222" {
		t.Fatalf("add = %+v %v", c2, err)
	}
	if _, err := f.svc.AddIBKR(ctx, a, "", "bad", "222"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad token: %v", err)
	}
	cs, err := f.svc.IBKRConnections(ctx, a)
	if err != nil || len(cs) != 2 {
		t.Fatalf("connections = %+v %v", cs, err)
	}
	c1 := cs[0]
	syncs := jobsOf[IBKRSyncArgs](f.jobs)
	if len(syncs) != 2 || syncs[0].ConnectionID != c1.ID || syncs[1].ConnectionID != c2.ID {
		t.Fatalf("queued = %+v", syncs)
	}
	w := NewIBKRSyncWorker(f.db, f.svc, f.flex, discard)
	if _, err := jobstest.Run(t, f.db, w, syncs[0], nil); err != nil {
		t.Fatal(err)
	}
	events := countRows(t, f, a, `SELECT count(*) FROM broker_events`)
	if _, err := jobstest.Run(t, f.db, w, syncs[1], nil); err != nil {
		t.Fatal(err)
	}
	// B through the second login: the same broker account, no duplicate event.
	if n := countRows(t, f, a, `SELECT count(*) FROM broker_events`); n != events {
		t.Errorf("events %d → %d", events, n)
	}
	if n := countRows(t, f, a, `SELECT count(*) FROM broker_accounts`); n != 2 {
		t.Errorf("accounts = %d", n)
	}
	st := f.syncState(t, a, syncs[1].ImportID)
	if st.run.Added != 0 || st.run.Duplicates == 0 || st.run.AccountID == nil || len(st.run.Details.Accounts) != 1 {
		t.Errorf("second run = %+v", st.run)
	}
	cs, _ = f.svc.IBKRConnections(ctx, a)
	if strings.Join(cs[1].AccountRefs, ",") != refB || len(cs[1].Accounts) != 1 || cs[1].Accounts[0].AccountRef != refB ||
		cs[1].LastRun == nil || cs[1].LastRun.ID != syncs[1].ImportID || cs[0].LastRun.ID != syncs[0].ImportID {
		t.Errorf("connections = %+v", cs)
	}
	v := f.accountsOf(t, a, ListMine)
	if !v[refB].positions[isinSAP].Quantity.Equal(d("5")) || !findEvent(t, v[refB].events, KindTransferIn, isinSAP).Internal() {
		t.Errorf("B = %+v", v[refB])
	}

	// Each connection has its own state: a token problem on one leaves the other alone.
	f.flex.respond = func(r FlexRange) ([]byte, error) {
		if f.flex.qid == "222" {
			return nil, &FlexError{Code: "1012"}
		}
		return multiRespond(full)(r)
	}
	_, _ = jobstest.Run(t, f.db, w, f.syncConn(t, a, c2.ID), nil) // cancelled: the token is rejected
	cs, _ = f.svc.IBKRConnections(ctx, a)
	if cs[0].Status != IBKRActive || cs[1].Status != IBKRNeedsToken {
		t.Errorf("states = %s %s", cs[0].Status, cs[1].Status)
	}

	// The daily job: one sync per connection that has a usable token.
	f.jobs.args = nil
	c3, err := f.svc.AddIBKR(ctx, a, "Third", "323456789012345678901234", "333")
	if err != nil {
		t.Fatal(err)
	}
	f.jobs.args = nil
	if _, err := jobstest.Run(t, f.db, NewIBKRDailyWorker(f.db, f.jobs), IBKRDailyArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	got := map[uuid.UUID]bool{}
	for _, s := range jobsOf[IBKRSyncArgs](f.jobs) {
		got[s.ConnectionID] = true
	}
	if len(got) != 2 || !got[c1.ID] || !got[c3.ID] {
		t.Errorf("fan-out = %v", got)
	}

	// Sync all, rename, remove one: the accounts and data stay.
	ims, err := f.svc.SyncAllIBKR(ctx, a)
	if err != nil || len(ims) != 3 {
		t.Errorf("sync all = %d %v", len(ims), err)
	}
	name := "Joint"
	if c, err := f.svc.UpdateIBKR(ctx, a, c1.ID, IBKRPatch{Label: &name}); err != nil || c.Label != "Joint" || c.Status != IBKRActive {
		t.Errorf("rename = %+v %v", c, err)
	}
	if err := f.svc.DeleteIBKR(ctx, a, c2.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteIBKR(ctx, b, c3.ID); !errors.Is(err, ErrNoIBKR) {
		t.Errorf("spouse removed the owner's connection: %v", err)
	}
	if _, err := f.svc.SyncIBKR(ctx, b, c1.ID); !errors.Is(err, ErrNoIBKR) {
		t.Errorf("spouse synced the owner's connection: %v", err)
	}
	if cs, _ := f.svc.IBKRConnections(ctx, a); len(cs) != 2 {
		t.Errorf("after delete = %+v", cs)
	}
	if n := countRows(t, f, a, `SELECT count(*) FROM broker_accounts`); n != 2 {
		t.Errorf("accounts after delete = %d", n)
	}
	if cs, _ := f.svc.IBKRConnections(ctx, b); len(cs) != 0 {
		t.Errorf("spouse sees %d connections", len(cs))
	}
	for i := len(cs); i < MaxIBKRConnections+1; i++ {
		_, err = f.svc.AddIBKR(ctx, a, "", fmt.Sprintf("4234567890123456789012%02d", i), "444")
	}
	if !errors.Is(err, ErrTooManyConnections) {
		t.Errorf("connection limit: %v", err)
	}
}

func TestMigrationMultiIBKRDownGuard(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	const file = "20261121060000_invest_multi_ibkr.sql"
	raw, err := os.ReadFile("../../migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	_, down, ok := strings.Cut(string(raw), "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	c1, err := f.svc.AddIBKR(ctx, a, "", "123456789012345678901234", "1")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := f.svc.AddIBKR(ctx, a, "", "223456789012345678901234", "2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddIBKR(ctx, f.hh.B, "", "323456789012345678901234", "3"); err != nil {
		t.Fatal(err)
	}
	owner, err := pgx.Connect(ctx, f.db.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	// Run as the migration role (RLS forced): the guard must still see every row.
	if _, err := owner.Exec(ctx, down); err == nil || !strings.Contains(err.Error(), "several IBKR connections") {
		t.Fatalf("down with two connections of one person: %v", err)
	}
	var n int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'ibkr_connections' AND column_name = 'label'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a failed down changed the schema: %d %v", n, err)
	}
	if err := f.svc.DeleteIBKR(ctx, a, c2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, down); err != nil {
		t.Fatalf("down with one connection per person: %v", err)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM pg_constraint WHERE conname = 'ibkr_connections_owner_id_key'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("unique constraint after down: %d %v", n, err)
	}
	var forced bool
	if err := owner.QueryRow(ctx, `SELECT relforcerowsecurity FROM pg_class WHERE relname = 'ibkr_connections'`).Scan(&forced); err != nil || !forced {
		t.Fatalf("RLS no longer forced: %v %v", forced, err)
	}
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM ibkr_connections WHERE id = $1`, c1.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("the owner role sees rows outside a scope: %d %v", n, err)
	}
}
