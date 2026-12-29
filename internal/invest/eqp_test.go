package invest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// eqpISIN is a synthetic ISIN with a valid check digit.
const eqpISIN = "US00000EQP03"

func eqpDay(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// eqpRates: 1 EUR = 1.10 USD in March, 1.20 USD in June (synthetic).
func eqpRates() fxport.Table {
	return fxport.NewTable(map[string][]fxport.Quote{"USD": {
		{Day: eqpDay("2026-03-16"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-06-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-09-01"), PerEUR: d("1.25")},
	}})
}

type fakeFX struct{ t fxport.Table }

func (f fakeFX) Table(context.Context, scope.Scope, []string, time.Time, time.Time) (fxport.Table, error) {
	return f.t, nil
}

// EquatePlusBatch books the rows of a history (testdata/eqp/history.json: what plugins/equateplus
// reads from its testdata/history.csv) at the ECB rates of their days.
func TestEquatePlusBatch(t *testing.T) {
	if !ValidISIN(eqpISIN) {
		t.Fatal("test ISIN invalid")
	}
	pf, err := jsonPlan{}.ReadPlan(readFixture(t, "eqp/history.json"), EquatePlusOptions{})
	if err != nil || pf.Kind != PlanHistory || pf.History == nil {
		t.Fatalf("history %+v %v", pf, err)
	}
	f := *pf.History
	if len(f.Rows) != 4 || f.Skipped != 1 {
		t.Fatalf("rows %d skipped %d: %+v", len(f.Rows), f.Skipped, f.Rows)
	}
	b, noRate := EquatePlusBatch(f, eqpRates())
	if noRate != 0 || len(b.Events) != 4 || b.Broker != BrokerEquatePlus {
		t.Fatalf("batch %+v (no rate %d)", b, noRate)
	}
	vest, stc := b.Events[0], b.Events[1]
	if vest.Kind != KindTransferIn || vest.Currency != "USD" || !IsVestEvent(SourceEquatePlus, vest.SourceID, vest.Kind) {
		t.Errorf("vest %+v", vest)
	}
	eqDec(t, "vest qty", vest.Quantity, "100")
	eqDec(t, "vest USD", vest.Amount, "11000")
	eqDec(t, "vest EUR", vest.AmountEUR, "10000") // 11 000 USD / 1.10
	eqDec(t, "fx", vest.FXRate, "0.9090909091")
	if stc.Kind != KindSell || !IsSellToCoverEvent(stc.SourceID, stc.Kind) {
		t.Errorf("sell to cover %+v", stc)
	}
	eqDec(t, "stc EUR", stc.AmountEUR, "4500")
	eqDec(t, "stc fee EUR", stc.FeeEUR, "10")
	eqDec(t, "june vest EUR", b.Events[2].AmountEUR, "5000") // 6 000 USD / 1.20
	if b.Events[3].Kind != KindTransferOut || !b.Events[3].Quantity.Equal(d("55")) {
		t.Errorf("transfer %+v", b.Events[3])
	}
	if b.Instruments[eqpISIN].Name != "EXAMPLE WIDGETS INC" || b.Instruments[eqpISIN].Kind != InstrumentStock {
		t.Errorf("instrument %+v", b.Instruments)
	}
	// A day without a rate is not guessed.
	_, noRate = EquatePlusBatch(f, fxport.Table{})
	if noRate != 4 {
		t.Errorf("no rates: %d", noRate)
	}
	// A row in euros converts at 1.
	eur := EquatePlusFile{Rows: []EquatePlusRow{{Kind: PlanVest, Date: eqpDay("2026-03-16"), ISIN: eqpISIN, Quantity: d("100"),
		Price: d("110"), Currency: "EUR", Amount: d("11000"), SourceID: "vest:R-1"}}}
	if b, _ := EquatePlusBatch(eur, fxport.Table{}); len(b.Events) != 1 || !b.Events[0].FXRate.Equal(decimal.NewFromInt(1)) {
		t.Errorf("EUR batch %+v", b.Events)
	}
}

// equityBasis matches a payslip vest to the plan's vest lot, a depot transfer's lots and the sales
// around it, and lists a transfer booked at the receiving broker's value.
func TestEquityBasisMatching(t *testing.T) {
	owner := uuid.New()
	plan := Account{ID: uuid.New(), OwnerID: owner, Broker: BrokerEquatePlus, Label: "EquatePlus", Visibility: scope.Private}
	ibkr := Account{ID: uuid.New(), OwnerID: owner, Broker: BrokerIBKR, Label: "IBKR", Visibility: scope.Household}
	inst := &Instrument{ID: uuid.New(), ISIN: eqpISIN, Name: "EXAMPLE WIDGETS INC"}
	vestEv := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferIn, TradeDate: eqpDay("2026-03-16"), Quantity: d("100"),
		Price: d("110"), Currency: "USD", AmountEUR: d("10000"), Source: SourceEquatePlus, SourceID: "vest:REL-1"}
	stc := Event{ID: uuid.New(), Instrument: inst, Kind: KindSell, TradeDate: eqpDay("2026-03-16"), Quantity: d("45"),
		AmountEUR: d("4500"), Source: SourceEquatePlus, SourceID: "sell_to_cover:STC-1"}
	payslip := uuid.New()
	lotTransfer := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferIn, TradeDate: eqpDay("2026-09-01"), Quantity: d("55"),
		AmountEUR: d("8250"), Source: SourceIBKR, SourceID: "t1",
		Lots: []TransferLot{{AcquiredOn: eqpDay("2026-03-16"), Quantity: d("55"), CostKnown: true, CostEUR: d("4455"), SourcePayslipID: &payslip}}}
	bareTransfer := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferIn, TradeDate: eqpDay("2026-10-01"), Quantity: d("10"),
		AmountEUR: d("1500"), Source: SourceIBKR, SourceID: "t2"}
	other := &Instrument{ID: uuid.New(), ISIN: "US0378331005", Name: "UNRELATED CORP"}
	otherBuy := Event{ID: uuid.New(), Instrument: other, Kind: KindBuy, TradeDate: eqpDay("2026-03-16"), Quantity: d("1"), AmountEUR: d("-100")}
	// An ESPP purchase lot of the plan the same week is a buy, not part of the RSU vest.
	espp := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferIn, TradeDate: eqpDay("2026-03-13"), Quantity: d("7"),
		AmountEUR: d("700"), Source: SourceEquatePlus, SourceID: "purchase:ESPP-1"}
	data := []accountData{{acct: plan, events: []Event{espp, vestEv, stc}}, {acct: ibkr, events: []Event{otherBuy, lotTransfer, bareTransfer}}}
	free := d("2000")
	vests := []payrollport.EquityVest{
		{PersonID: owner, PayslipID: payslip, Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU,
			Amount: d("10000"), TaxFree: &free, Visibility: scope.Household},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2025-03-01"), Amount: d("9000")},
		{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-05-01"),
			Kind: payrollport.EquityPurchase, Amount: d("300")},
	}
	prices := PriceBook{}
	prices.Add(inst.ID, PriceMark{AsOf: eqpDay("2026-10-01"), PriceEUR: d("150")})
	b := equityBasis(2026, vests, data, prices)
	if len(b.Tranches) != 1 {
		t.Fatalf("tranches %+v", b.Tranches)
	}
	tr := b.Tranches[0]
	if tr.Record == nil || !tr.Record.Shares.Equal(d("100")) || !tr.Record.PriceEUR.Equal(d("100")) || tr.ISIN != eqpISIN {
		t.Fatalf("record %+v", tr.Record)
	}
	if len(tr.Lots) != 3 || tr.Lots[0].Kind != "buy" || tr.Lots[1].Kind != "vest" || tr.Lots[2].Kind != "transfer" || !tr.Lots[2].FromPayslip {
		t.Errorf("lots %+v", tr.Lots)
	}
	if len(tr.Sales) != 1 || !tr.Sales[0].SellToCover || tr.Visibility != scope.Private || tr.TaxFree == nil {
		t.Errorf("sales %+v visibility %s", tr.Sales, tr.Visibility)
	}
	if len(b.Transfers) != 1 || b.Transfers[0].EventID != bareTransfer.ID || b.Transfers[0].MarketPrice == nil {
		t.Fatalf("transfers %+v", b.Transfers)
	}
	if refs := b.Transfers[0].Vests; len(refs) != 2 || refs[0].PriceEUR == nil || !refs[0].PriceEUR.Equal(d("100")) || refs[1].PriceEUR != nil {
		t.Errorf("vest refs %+v", b.Transfers[0].Vests)
	}
}

func TestImportEquatePlusCSV(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{eqpRates()})
	data := readFixture(t, "eqp/history.json")
	in := ImportFile{Filename: "transactions.csv", Data: data, ISIN: eqpISIN}
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if im.Status != ImportDone || im.Added != 4 || im.Skipped != 1 || im.AccountID == nil || im.Source != SourceEquatePlus {
		t.Fatalf("first import = %+v", im)
	}
	again, err := f.svc.ImportEquatePlusCSV(ctx, a, in)
	if err != nil || again.Added != 0 || again.Duplicates != 4 || *again.AccountID != *im.AccountID {
		t.Fatalf("re-import = %+v %v", again, err)
	}
	accts, err := f.svc.ListAccounts(ctx, a, ListAll)
	if err != nil || len(accts) != 1 || accts[0].Broker != BrokerEquatePlus || accts[0].Domestic {
		t.Fatalf("accounts %+v %v", accts, err)
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, nil)
	if err != nil || len(ps) != 1 {
		t.Fatalf("positions %+v %v", ps, err)
	}
	// 100 vested − 45 sold − 55 transferred out + 50 vested in June: the June lot at 100 €/share.
	eqDec(t, "qty", ps[0].Quantity, "50")
	eqDec(t, "cost", ps[0].CostEUR, "5000")
	// The sell to cover at the vest value: no gain beyond the fee.
	rep, err := f.svc.Income(ctx, a, ListAll, 2026)
	if err != nil || len(rep.Accounts) != 1 {
		t.Fatalf("income %+v %v", rep, err)
	}
	eqDec(t, "stock losses (fee)", rep.Accounts[0].Income.Lines.StockLosses, "10")

	// R133 facts: the payslip vest of March matches the plan's lot and its sale.
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{{PersonID: a.UserID, PayslipID: uuid.New(),
		Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU, Amount: d("10000")}}})
	eb, err := f.svc.EquityBasis(ctx, a, 2026)
	if err != nil || !eb.Available || len(eb.Tranches) != 1 {
		t.Fatalf("equity basis %+v %v", eb, err)
	}
	if tr := eb.Tranches[0]; tr.Record == nil || len(tr.Sales) != 1 || !tr.Sales[0].SellToCover || len(tr.Lots) != 1 {
		t.Errorf("tranche %+v", tr)
	}
	// The spouse sees none of it (private account).
	eb, err = f.svc.EquityBasis(ctx, f.hh.B, 2026)
	if err != nil || len(eb.Tranches) != 0 {
		t.Errorf("spouse %+v %v", eb, err)
	}
	// Another account of the caller's that is no share plan is refused.
	other, _, err := f.svc.CreateAccount(ctx, a, CreateAccountInput{Broker: BrokerTradeRepublic, Label: "TR"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{AccountID: &other.ID, Data: data, ISIN: eqpISIN}); !errors.Is(err, ErrInvalid) {
		t.Errorf("TR account: %v", err)
	}
}

// An EquatePlus release confirmation PDF goes through the broker PDF pipeline with its own schema;
// the vest and sell to cover the CSV already booked are recognised, not booked twice.
func TestImportEquatePlusPDF(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{eqpRates()})
	csv, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: readFixture(t, "eqp/history.json"), ISIN: eqpISIN})
	if err != nil {
		t.Fatal(err)
	}
	// What plugins/equateplus reads from the extractor's answer (testdata/eqp/release_extraction.json):
	// two vests, REL-0001 and REL-0005, no ISIN printed.
	f.ex.json = string(readFixture(t, "eqp/release_extraction.json"))
	im, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "release.pdf", Data: []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n"), Broker: BrokerEquatePlus})
	if err != nil || *im.AccountID != *csv.AccountID {
		t.Fatalf("queued %+v %v", im, err)
	}
	args := jobsOf[PDFArgs](f.jobs)
	if _, err := jobstest.Run(t, f.db, NewPDFWorker(f.db, f.svc, f.ex, discard), args[len(args)-1], nil); err != nil {
		t.Fatal(err)
	}
	if f.ex.req.Task != testPlanTask || f.ex.req.Policy.AllowFallback {
		t.Errorf("request %+v", f.ex.req)
	}
	var out Import
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		out, err = getImport(ctx, tx, im.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The ISIN comes from the account's one security; March is the CSV's vest, September new.
	if out.Status != ImportDone || out.Added != 1 || out.Duplicates != 1 {
		t.Fatalf("pdf import %+v", out)
	}
	ps, _ := f.svc.Positions(ctx, a, ListAll, nil)
	if len(ps) != 1 {
		t.Fatalf("positions %+v", ps)
	}
	eqDec(t, "qty", ps[0].Quantity, "70")
	eqDec(t, "cost", ps[0].CostEUR, "7000") // June 5 000 + September 2 500 USD / 1.25
}
