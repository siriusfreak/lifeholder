package invest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// inferFixture: one February vest of 225 shares at the plan, 100 sold to cover (125 left), and
// IBKR's transfer in of those 125 on 28.4. — before any record of the plan says they left.
func inferFixture(t *testing.T) (*fixture, Account, uuid.UUID, uuid.UUID) {
	t.Helper()
	f, plan := planFixture(t)
	ibkr, trIn := f.ibkrTransferIn(t, f.hh.A, "U7654321", "2026-04-28", "125", "10000")
	return f, ibkr, plan, trIn
}

// planFixture: the February vest alone (125 shares at the plan, nothing at IBKR yet).
func planFixture(t *testing.T) (*fixture, uuid.UUID) {
	t.Helper()
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{
		{PersonID: a.UserID, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU,
			Amount: d("13500"), SoldToCover: dp2("6000")}}})
	vd := eqpDay("2026-02-28")
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("66.0000", "US$ 6,600.00", "225"), Date: &vd, ISIN: eqpISIN})
	if err != nil || im.AccountID == nil {
		t.Fatalf("vest %+v %v", im, err)
	}
	return f, *im.AccountID
}

// ibkrEvents books events in the owner's IBKR account ref as an IBKR sync does and returns their
// ids in order.
func (f *fixture) ibkrEvents(t *testing.T, ref string, evs ...NewEvent) []uuid.UUID {
	t.Helper()
	sc := f.hh.A
	var ids []uuid.UUID
	err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		acct, _, err := ensureAccount(ctx, tx, sc, newAccount{broker: BrokerIBKR, ref: ref, label: "IBKR " + ref})
		if err != nil {
			return err
		}
		imp, err := insertImport(ctx, tx, sc, acct.Visibility, &acct.ID, SourceIBKR, ImportRunning, "", nil)
		if err != nil {
			return err
		}
		b := Batch{Broker: BrokerIBKR, BaseCurrency: "EUR"}
		b.AddInstrument(InstrumentInfo{ISIN: eqpISIN, Name: "EXAMPLE WIDGETS INC", Currency: "USD", Kind: InstrumentStock})
		for _, e := range evs {
			e.ISIN, e.Currency, e.FXRate, e.AmountEUR = eqpISIN, "EUR", d("1"), e.Amount
			b.Events = append(b.Events, e)
		}
		if _, err := f.svc.apply(ctx, tx, sc, acct, b, imp, SourceIBKR, nil, "ingest"); err != nil {
			return err
		}
		for _, e := range evs {
			var id uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT id FROM broker_events WHERE account_id = $1 AND source_id = $2`, acct.ID,
				e.SourceID).Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// Shares moved between two IBKR accounts of the owner whose receiving side syncs first (another
// login, or the sender skipped in that run): the plan's transfer inferred meanwhile goes as soon as
// the sender's transfer out arrives, and the two IBKR sides pair; the plan keeps its shares.
func TestInferredPlanTransferYieldsToIBKRSender(t *testing.T) {
	f, plan := planFixture(t)
	a := f.hh.A
	f.ibkrEvents(t, "U1000001", NewEvent{Kind: KindBuy, TradeDate: eqpDay("2026-09-01"), Quantity: d("100"), Price: d("100"),
		Amount: d("-10000"), SourceID: "trade:u1-buy"})
	in := f.ibkrEvents(t, "U2000002", NewEvent{Kind: KindTransferIn, TradeDate: eqpDay("2026-10-01"), Quantity: d("100"),
		Amount: d("12000"), SourceID: "reconcile:u2-in"})[0]
	f.runSyncInternal(t, a)
	if inf, _ := inferredRows(f.planRows(t, plan)); inf != 1 {
		t.Fatalf("the plan explains the transfer in until the sender is known %+v", f.planRows(t, plan))
	}

	out := f.ibkrEvents(t, "U1000001", NewEvent{Kind: KindTransferOut, TradeDate: eqpDay("2026-10-01"), Quantity: d("100"),
		SourceID: "reconcile:u1-out"})[0]
	f.runSyncInternal(t, a)
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 0 || outs != 0 {
		t.Fatalf("inferred transfer kept %+v", f.planRows(t, plan))
	}
	ev, err := f.svc.Transfer(ctx, a, in)
	if err != nil || ev.Linked == nil || *ev.Linked != out || len(ev.Lots) != 1 || !ev.Lots[0].Inherited() ||
		!ev.Lots[0].AcquiredOn.Equal(eqpDay("2026-09-01")) || !ev.Lots[0].CostEUR.Equal(d("10000")) {
		t.Fatalf("receiving side %+v %v", ev, err)
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, &plan)
	if err != nil || len(ps) != 1 || !ps[0].Quantity.Equal(d("125")) {
		t.Fatalf("plan position %+v %v", ps, err)
	}
	f.runSyncInternal(t, a)
	if inf, _ := inferredRows(f.planRows(t, plan)); inf != 0 {
		t.Fatal("inferred again")
	}

	// The sender already booked: nothing is inferred at all, even before linkInternalTransfers
	// pairs the two.
	g, _ := planFixture(t)
	g.ibkrEvents(t, "U1000001", NewEvent{Kind: KindBuy, TradeDate: eqpDay("2026-09-01"), Quantity: d("100"), Price: d("100"),
		Amount: d("-10000"), SourceID: "trade:u1-buy"},
		NewEvent{Kind: KindTransferOut, TradeDate: eqpDay("2026-10-01"), Quantity: d("100"), SourceID: "reconcile:u1-out"})
	g.ibkrEvents(t, "U2000002", NewEvent{Kind: KindTransferIn, TradeDate: eqpDay("2026-10-03"), Quantity: d("100"),
		Amount: d("12000"), SourceID: "reconcile:u2-in"})
	if err := g.db.InScope(ctx, g.hh.A, func(tx pgx.Tx) error {
		inferred, _, err := inferPlanTransfers(ctx, tx, g.hh.A, mustPlans(ctx, t, tx))
		if err != nil || len(inferred) != 0 {
			t.Errorf("inferred %v %v", inferred, err)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func mustPlans(c context.Context, t *testing.T, tx pgx.Tx) []Account {
	t.Helper()
	plans, err := planAccounts(c, tx)
	if err != nil || len(plans) != 1 {
		t.Fatalf("plans %v %v", plans, err)
	}
	return plans
}

// Of two IBKR transfers in of the plan's security the one that moved the plan's position takes it,
// even when a small one from elsewhere came first.
func TestInferredPlanTransferPrefersLargerQuantity(t *testing.T) {
	f, plan := planFixture(t)
	a := f.hh.A
	ids := f.ibkrEvents(t, "U7654321",
		NewEvent{Kind: KindTransferIn, TradeDate: eqpDay("2026-09-01"), Quantity: d("50"), Amount: d("6000"), SourceID: "reconcile:50"},
		NewEvent{Kind: KindTransferIn, TradeDate: eqpDay("2026-09-10"), Quantity: d("125"), Amount: d("15000"), SourceID: "reconcile:125"})
	f.runSyncInternal(t, a)
	rows := f.planRows(t, plan)
	if inf, outs := inferredRows(rows); inf != 1 || outs != 1 {
		t.Fatalf("plan rows %+v", rows)
	}
	for _, r := range rows {
		if r.Kind == KindTransferOut && (!r.Quantity.Equal(d("125")) || r.SourceID != InferredTransferSourcePrefix+ids[1].String()) {
			t.Errorf("inferred %+v", r)
		}
	}
	if ev, _ := f.svc.Transfer(ctx, a, ids[0]); ev.Linked != nil {
		t.Error("the small transfer in took the plan's shares")
	}
}

// The plan's record replaces the inferred transfer by the rule that links it: the nearer of
// execution and settlement day, and the destination it names.
func TestSamePlanTransfer(t *testing.T) {
	inst := uuid.New()
	ibkrDay := eqpDay("2026-05-01")
	settled := eqpDay("2026-04-28")
	o := planOut{instrument: inst, day: eqpDay("2026-04-06"), settled: &settled, qty: d("140"), destination: "U7654321"}
	if !samePlanTransfer(o, inst, d("140"), ibkrDay, "U7654321") {
		t.Error("executed 25 days, settled 3 days before the IBKR day: the same transfer")
	}
	if samePlanTransfer(o, inst, d("140"), ibkrDay, "U1111111") {
		t.Error("another destination account")
	}
	if samePlanTransfer(o, inst, d("135"), ibkrDay, "U7654321") || samePlanTransfer(o, uuid.New(), d("140"), ibkrDay, "") {
		t.Error("another quantity or security")
	}
	o.settled, o.destination = nil, ""
	if samePlanTransfer(o, inst, d("140"), ibkrDay, "U7654321") {
		t.Error("executed 25 days before, unsettled: not the same")
	}
	o.day = eqpDay("2026-04-13")
	if !samePlanTransfer(o, inst, d("140"), ibkrDay, "U7654321") {
		t.Error("executed 18 days before: possibly the same")
	}
}

// A plan import and an IBKR sync of the same owner at once: both lock the IBKR accounts before the
// plan, so neither deadlocks (the sync writes the plan's inferred transfer, the import links).
func TestInferredPlanTransferConcurrentImportAndSync(t *testing.T) {
	f, _, plan, _ := inferFixture(t)
	a := f.hh.A
	syncErr := make(chan error, 1)
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := f.svc.resolveEquatePlusAccount(ctx, tx, a, ImportFile{AccountID: &plan}); err != nil {
			return err
		}
		go func() {
			syncErr <- f.db.InScope(ctx, a, func(tx pgx.Tx) error {
				if err := lockIBKRAccounts(ctx, tx); err != nil {
					return err
				}
				_, err := f.svc.syncInternal(ctx, tx, a, "ingest")
				return err
			})
		}()
		time.Sleep(300 * time.Millisecond) // the sync runs as far as it can
		_, err := f.svc.syncPlanTransfers(ctx, tx, a, plan)
		return err
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if err := <-syncErr; err != nil {
		t.Fatalf("sync: %v", err)
	}
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 1 || outs != 1 {
		t.Fatalf("plan rows %+v", f.planRows(t, plan))
	}
}

// runSyncInternal runs what every IBKR sync runs after reconciling.
func (f *fixture) runSyncInternal(t *testing.T, sc scope.Scope) {
	t.Helper()
	if err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := f.svc.syncInternal(ctx, tx, sc, "ingest")
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func inferredRows(rows []planRow) (inferred, outs int) {
	for _, r := range rows {
		if r.Kind != KindTransferOut {
			continue
		}
		outs++
		if strings.HasPrefix(r.SourceID, InferredTransferSourcePrefix) {
			inferred++
		}
	}
	return inferred, outs
}

// The IBKR sync infers the plan's transfer out: the shares leave the plan on the IBKR day, the IBKR
// side takes the vest's lots, the owner sees a hint; the spouse sees nothing of the plan. The plan's
// confirmation uploaded later replaces the inferred transfer and links in its place.
func TestInferredPlanTransfer(t *testing.T) {
	f, _, plan, trIn := inferFixture(t)
	a, b := f.hh.A, f.hh.B
	f.runSyncInternal(t, a)

	rows := f.planRows(t, plan)
	if inf, outs := inferredRows(rows); inf != 1 || outs != 1 {
		t.Fatalf("plan rows %+v", rows)
	}
	for _, r := range rows {
		if r.Kind == KindTransferOut && (!r.TradeDate.Equal(eqpDay("2026-04-28")) || !r.Quantity.Equal(d("125")) || !r.Linked) {
			t.Errorf("inferred transfer %+v", r)
		}
	}
	ev, err := f.svc.Transfer(ctx, a, trIn)
	if err != nil || ev.Linked == nil || len(ev.Lots) != 1 || !ev.Lots[0].Inherited() || !ev.Lots[0].CostEUR.Equal(d("7500")) ||
		!ev.Lots[0].AcquiredOn.Equal(eqpDay("2026-02-28")) {
		t.Fatalf("ibkr side %+v %v", ev, err)
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, nil)
	if err != nil || len(ps) != 1 || ps[0].Broker != BrokerIBKR || !ps[0].Quantity.Equal(d("125")) {
		t.Fatalf("positions: the shares count once %+v %v", ps, err)
	}
	// Net worth: the plan holds nothing after the IBKR day.
	vs, err := f.svc.Valuations(ctx, a, []time.Time{eqpDay("2026-04-30")})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.AccountID == plan && !v.Securities.IsZero() {
			t.Errorf("plan value after the move %+v", v)
		}
	}
	// The owner's event list marks it.
	page, err := f.svc.Events(ctx, a, EventFilter{Kind: KindTransferOut})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("events %+v %v", page, err)
	}
	if api := eventAPI(page.Items[0], a); api.InferredTransfer == nil || !*api.InferredTransfer {
		t.Errorf("event api %+v", api)
	}
	// The spouse sees neither the plan nor its inferred transfer.
	if page, err := f.svc.Events(ctx, b, EventFilter{}); err != nil || len(page.Items) != 0 {
		t.Errorf("spouse events %+v %v", page.Items, err)
	}
	// «По годам» nets the pair out like any move from the plan.
	if yr, err := f.svc.Years(ctx, a, ListAll); err != nil || len(yr.Rows) == 0 || yr.Rows[0].Transfers.InCount != 0 ||
		yr.Rows[0].Transfers.OutCount != 0 {
		t.Errorf("years %+v %v", yr, err)
	}
	// Another sync changes nothing.
	f.runSyncInternal(t, a)
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 1 || outs != 1 {
		t.Fatalf("second sync")
	}

	// The confirmation arrives: one transfer out — the plan's —, linked to the IBKR side.
	f.svc.docs = &textDocs{fakeDocs: f.docs, texts: confirmationText("U7654321")}
	pdf, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "confirmation.pdf", Data: []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")})
	if err != nil || pdf.Status != ImportDone || pdf.Added != 1 || pdf.Duplicates != 0 || pdf.Details.Linked != 1 ||
		pdf.Details.Transfer == nil || pdf.Details.Transfer.Receiving != "IBKR U7654321" ||
		slicesContains(pdf.Details.Notes, "transfer_not_received") {
		t.Fatalf("confirmation %+v %v", pdf, err)
	}
	rows = f.planRows(t, plan)
	if inf, outs := inferredRows(rows); inf != 0 || outs != 1 {
		t.Fatalf("after the confirmation %+v", rows)
	}
	for _, r := range rows {
		if r.Kind == KindTransferOut && (r.SourceID != TransferOutSourcePrefix+"TEST000000000001" || !r.Linked ||
			!r.TradeDate.Equal(eqpDay("2026-04-14"))) {
			t.Errorf("plan's transfer %+v", r)
		}
	}
	ev, _ = f.svc.Transfer(ctx, a, trIn)
	if ev.Linked == nil || len(ev.Lots) != 1 || !ev.Lots[0].Inherited() || !ev.Lots[0].CostEUR.Equal(d("7500")) {
		t.Fatalf("ibkr side after the confirmation %+v", ev.Lots)
	}
	f.runSyncInternal(t, a)
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 0 || outs != 1 {
		t.Fatalf("sync after the confirmation")
	}
}

// A transfer row of the plan's history CSV replaces the inferred transfer as well.
func TestInferredPlanTransferHistoryCSV(t *testing.T) {
	f, _, plan, trIn := inferFixture(t)
	a := f.hh.A
	f.runSyncInternal(t, a)
	// A history of one transfer out, TR-0125 of 125 shares on 15 April (testdata/eqp/history_transfer.json).
	csv := readFixture(t, "eqp/history_transfer.json")
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: csv, AccountID: &plan, ISIN: eqpISIN})
	if err != nil || im.Added != 1 {
		t.Fatalf("history %+v %v", im, err)
	}
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 0 || outs != 1 {
		t.Fatalf("after the history %+v", f.planRows(t, plan))
	}
	if ev, _ := f.svc.Transfer(ctx, a, trIn); ev.Linked == nil {
		t.Error("the history's transfer is not linked")
	}
}

// An inferred transfer goes when its IBKR side goes; none is inferred for more shares than the plan
// holds.
func TestInferredPlanTransferWithdrawn(t *testing.T) {
	f, ibkr, plan, trIn := inferFixture(t)
	a := f.hh.A
	f.runSyncInternal(t, a)
	if inf, _ := inferredRows(f.planRows(t, plan)); inf != 1 {
		t.Fatal("not inferred")
	}
	// A later sync no longer finds the IBKR transfer (reconciliation dropped it).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error { return deleteEvents(ctx, tx, []uuid.UUID{trIn}) }); err != nil {
		t.Fatal(err)
	}
	f.runSyncInternal(t, a)
	if inf, outs := inferredRows(f.planRows(t, plan)); inf != 0 || outs != 0 {
		t.Fatalf("after the IBKR side went %+v", f.planRows(t, plan))
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, &plan)
	if err != nil || len(ps) != 1 || !ps[0].Quantity.Equal(d("125")) {
		t.Fatalf("plan position back %+v %v", ps, err)
	}

	// 200 arrive at IBKR: the plan never held that many after its sale to cover.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		imp, err := insertImport(ctx, tx, a, ibkr.Visibility, &ibkr.ID, SourceIBKR, ImportRunning, "", nil)
		if err != nil {
			return err
		}
		bt := Batch{Broker: BrokerIBKR, BaseCurrency: "EUR"}
		bt.AddInstrument(InstrumentInfo{ISIN: eqpISIN, Name: "EXAMPLE WIDGETS INC", Currency: "USD", Kind: InstrumentStock})
		bt.Events = append(bt.Events, NewEvent{ISIN: eqpISIN, Kind: KindTransferIn, TradeDate: eqpDay("2026-05-05"),
			Quantity: d("200"), Currency: "EUR", Amount: d("16000"), FXRate: d("1"), AmountEUR: d("16000"), SourceID: "reconcile:200"})
		_, err = f.svc.apply(ctx, tx, a, ibkr, bt, imp, SourceIBKR, nil, "ingest")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.runSyncInternal(t, a)
	if inf, _ := inferredRows(f.planRows(t, plan)); inf != 0 {
		t.Fatalf("inferred for more than the plan holds %+v", f.planRows(t, plan))
	}
}
