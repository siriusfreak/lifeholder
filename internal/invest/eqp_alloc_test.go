package invest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/internal/invest/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// allocTransfer is an invented allocations download of a transfer, 125 shares of two grants, as
// plugins/equateplus reads it (testdata/eqp/alloc_transfer.json).
var allocTransfer = testdata("eqp/alloc_transfer.json")

// allocRecord is what plugins/equateplus reads from a vest download of shares (one grant per
// entry) at price (US$ per share) with tax («US$ 6,600.00») withheld on the first grant; the key
// stands for the file's content.
func allocRecord(price string, tax string, shares ...string) EquatePlusAllocations {
	num := func(s string) decimal.Decimal {
		return d(strings.NewReplacer("US$", "", ",", "", " ", "").Replace(s))
	}
	a := EquatePlusAllocations{Layout: AllocVest, Plan: "Restricted Stock", Instrument: "Restricted Stock", Price: num(price),
		Currency: "USD", Tax: num(tax).Abs(), Grants: len(shares)}
	for _, s := range shares {
		a.Shares = a.Shares.Add(num(s))
	}
	sum := sha256.Sum256([]byte(price + "|" + tax + "|" + strings.Join(shares, "|")))
	a.Key = hex.EncodeToString(sum[:12])
	return a
}

// allocVest is that download as the stand-in reads it.
func allocVest(price string, tax string, shares ...string) []byte {
	a := allocRecord(price, tax, shares...)
	b, err := json.Marshal(planStandIn{Plan: &PlanFile{Kind: PlanAllocations, Allocations: &a}})
	if err != nil {
		panic(err)
	}
	return b
}

// allocRecord stays what the plugin reads (testdata/eqp/alloc_vest_sample.json), its key aside.
func TestAllocRecordIsWhatThePluginReads(t *testing.T) {
	got := allocRecord("66.0000", "US$ 6,600.00", "150", "1,125", "15")
	p := readPlanFixture(readFixture(t, "eqp/alloc_vest_sample.json"))
	if p.Plan == nil || p.Plan.Allocations == nil {
		t.Fatal("no allocations in the sample")
	}
	want := *p.Plan.Allocations
	if want.Key == "" {
		t.Fatal("the plugin's download has no key")
	}
	want.Key, got.Key = "", ""
	wb, _ := json.Marshal(want)
	gb, _ := json.Marshal(got)
	if string(wb) != string(gb) {
		t.Fatalf("allocRecord %s, the plugin reads %s", gb, wb)
	}
}

func TestSellToCoverShares(t *testing.T) {
	if n := SellToCoverShares(d("6600"), d("66"), d("225")); !n.Equal(d("100")) {
		t.Errorf("exact: %s", n)
	}
	if n := SellToCoverShares(d("6601"), d("66"), d("225")); !n.Equal(d("101")) {
		t.Errorf("rounded up: %s", n)
	}
	if n := SellToCoverShares(d("99999"), d("66"), d("10")); !n.Equal(d("10")) {
		t.Errorf("capped: %s", n)
	}
}

// confirmationText is the text layer of an invented «Confirmation of transfer» of 125 shares to
// account as the stand-in reads it (testdata/eqp/confirmation_<account>.json: what plugins/equateplus
// reads from the PDF's text).
func confirmationText(account string) []string {
	return []string{testdata("eqp/confirmation_" + account + ".json")}
}

// vestRates: 1 EUR = 1.10 USD until April, 1.20 USD from mid May (synthetic).
func vestRates() fxport.Table {
	return fxport.NewTable(map[string][]fxport.Quote{"USD": {
		{Day: eqpDay("2026-01-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-02-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-03-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-04-20"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-05-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-06-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-07-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-08-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-09-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-10-10"), PerEUR: d("1.20")},
	}})
}

func dp2(s string) *decimal.Decimal { v := d(s); return &v }

// Three invented payslip vests: February's on the March payslip with a sell-to-cover (13 770 €,
// 6 000 € sold), May's on the June payslip with one (18 000 €, 8 000 €), August's on the September
// payslip with the tax from the wage (15 000 €).
func vestTranches(owner uuid.UUID) []port.VestTranche {
	return []port.VestTranche{
		{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-03-01"), Kind: "rsu", Value: d("13770"), SoldToCover: dp2("6000")},
		{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-06-01"), Kind: "rsu", Value: d("18000"), SoldToCover: dp2("8000")},
		{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-09-01"), Kind: "rsu", Value: d("15000")},
	}
}

// TestVestMatchStandIn: the stand-in matcher gives the answers plugins/equateplus's MatchVest gives
// (testdata/eqp/vest_matches.json, written by the plugin's TestVestStandIn).
func TestVestMatchStandIn(t *testing.T) {
	var file struct {
		Rates map[string][]fxport.Quote `json:"rates"`
		Cases []struct {
			Name      string                `json:"name"`
			Alloc     EquatePlusAllocations `json:"alloc"`
			Vests     []PayslipVest         `json:"vests"`
			Day       *time.Time            `json:"day"`
			Ranked    []VestFit             `json:"ranked"`
			Best      int                   `json:"best"`
			Ambiguous bool                  `json:"ambiguous"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(readFixture(t, "eqp/vest_matches.json"), &file); err != nil || len(file.Cases) == 0 {
		t.Fatalf("cases %+v %v", file, err)
	}
	rates := fxport.NewTable(file.Rates)
	for _, c := range file.Cases {
		ranked, best, amb := testMatchVest(c.Alloc, c.Vests, rates, c.Day)
		got, _ := json.Marshal(ranked)
		want, _ := json.Marshal(c.Ranked)
		if best != c.Best || amb != c.Ambiguous || string(got) != string(want) {
			t.Errorf("%s: %s best %d ambiguous %v, the plugin's %s best %d ambiguous %v", c.Name, got, best, amb, want, c.Best,
				c.Ambiguous)
		}
	}
}

// matchVests maps the matcher's answer back to the payslip vests.
func TestMatchVestAllocation(t *testing.T) {
	owner := uuid.New()
	tr := vestTranches(owner)
	parse := allocRecord
	matchVestAllocation := func(a EquatePlusAllocations, tr []port.VestTranche, rates fxport.Table, day *time.Time) matched {
		ranked, best, amb := matchVests(testMatchVest, a, tr, rates, day)
		return matched{ranked, best, amb}
	}
	pickVest := func(m matched) (*VestMatch, bool) { return m.best, m.ambiguous }
	february := parse("66.0000", "US$ 6,600.00", "225") // 13 500 € at 1.10, tax 6 000 €
	may := parse("120.0000", "US$ 9,600.00", "180")     // 18 000 € at 1.20, tax 8 000 €
	august := parse("120.0000", "US$ 7,200.00", "150")  // 15 000 € at 1.20, the tax from the wage
	for name, c := range map[string]struct {
		a    EquatePlusAllocations
		want time.Time
	}{"february": {february, eqpDay("2026-03-01")}, "may": {may, eqpDay("2026-06-01")}, "august": {august, eqpDay("2026-09-01")}} {
		ms := matchVestAllocation(c.a, tr, vestRates(), nil)
		best, amb := pickVest(ms)
		if best == nil || amb || !best.Tranche.Period.Equal(c.want) {
			t.Errorf("%s: %+v (ambiguous %v) of %+v", name, best, amb, ms)
		}
	}
	// February: the payslip's value is 2 % off the plan's; the tax matches the sell-to-cover.
	best, _ := pickVest(matchVestAllocation(february, tr, vestRates(), nil))
	if best.TaxOff == nil || !best.TaxOff.IsZero() || best.ValueOff.LessThan(d("0.019")) {
		t.Errorf("february deviations %+v", best)
	}
	// Payroll values the shares its own way: a sell-to-cover vest 3 % off in value but exact in tax
	// beats a vest without one that is only 2 % off in value.
	close := []port.VestTranche{
		{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-06-01"), Kind: "rsu", Value: d("18540"), SoldToCover: dp2("8000")},
		{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-09-01"), Kind: "rsu", Value: d("18360")},
	}
	if best, amb := pickVest(matchVestAllocation(may, close, vestRates(), nil)); best == nil || amb || !best.Tranche.Period.Equal(eqpDay("2026-06-01")) {
		t.Errorf("tax decides: %+v %v", best, amb)
	}
	// Two payslip vests of the same value and no tax to tell them apart: ambiguous, unless the
	// day is given.
	twin := append(vestTranches(owner), port.VestTranche{PersonID: owner, PayslipID: uuid.New(), Period: eqpDay("2026-08-01"),
		Kind: "rsu", Value: d("15000")})
	if best, amb := pickVest(matchVestAllocation(august, twin, vestRates(), nil)); best != nil || !amb {
		t.Errorf("twin: %+v %v", best, amb)
	}
	day := eqpDay("2026-09-15")
	if best, amb := pickVest(matchVestAllocation(august, twin, vestRates(), &day)); best == nil || amb || !best.Tranche.Period.Equal(eqpDay("2026-09-01")) {
		t.Errorf("twin with the day: %+v %v", best, amb)
	}
	// Nothing near: no match.
	far := parse("10.0000", "US$ 100.00", "10")
	if best, amb := pickVest(matchVestAllocation(far, tr, vestRates(), nil)); best != nil || amb {
		t.Errorf("far: %+v", best)
	}
	// ESPP purchases are no RSU vests.
	espp := []port.VestTranche{{PersonID: owner, Period: eqpDay("2026-06-01"), Kind: "purchase", Value: d("18000")}}
	if ms := matchVestAllocation(may, espp, vestRates(), nil); len(ms.ranked) != 0 {
		t.Errorf("espp %+v", ms)
	}
}

// matched is matchVests' answer.
type matched struct {
	ranked    []VestMatch
	best      *VestMatch
	ambiguous bool
}

func TestVestDay(t *testing.T) {
	owner := uuid.New()
	tr := vestTranches(owner)
	// February: acquisition lots the owner entered for a later depot transfer name the day.
	tr[0].Lots = []port.BasisLot{{Kind: port.LotTransfer, Acquired: eqpDay("2026-02-28"), Quantity: d("125")},
		{Kind: port.LotBuy, Acquired: eqpDay("2026-02-27"), Quantity: d("999")}}
	if day, src := vestDay(tr[0], tr); src != DateLots || !day.Equal(eqpDay("2026-02-28")) {
		t.Errorf("lots: %s %s", day, src)
	}
	// May follows February's pattern (last day of the month before the payslip month): proposed only.
	if day, src := vestDay(tr[1], tr); src != DatePattern || !day.Equal(eqpDay("2026-05-31")) {
		t.Errorf("pattern: %s %s", day, src)
	}
	// The plan's own record wins.
	tr[2].Record = &port.VestRecord{Date: eqpDay("2026-08-28")}
	if day, src := vestDay(tr[2], tr); src != DatePlan || !day.Equal(eqpDay("2026-08-28")) {
		t.Errorf("record: %s %s", day, src)
	}
	// Nothing known anywhere.
	if _, src := vestDay(vestTranches(owner)[1], vestTranches(owner)); src != DateNone {
		t.Errorf("none: %s", src)
	}
	if got := patternDay(eqpDay("2026-04-01"), eqpDay("2026-04-15"), eqpDay("2026-02-01")); !got.Equal(eqpDay("2026-02-15")) {
		t.Errorf("same day: %s", got)
	}
	if got := patternDay(eqpDay("2026-04-01"), eqpDay("2026-03-31"), eqpDay("2026-03-01")); !got.Equal(eqpDay("2026-02-28")) {
		t.Errorf("month end: %s", got)
	}
}

func TestPairPlanTransfers(t *testing.T) {
	inst, other := uuid.New(), uuid.New()
	settled := eqpDay("2026-04-28")
	out := planOut{id: uuid.New(), instrument: inst, day: eqpDay("2026-04-14"), settled: &settled, qty: d("125"), destination: "U1234567"}
	in := func(day, qty, ref string, i uuid.UUID) planIn {
		return planIn{id: uuid.New(), instrument: i, day: eqpDay(day), qty: d(qty), accountRef: ref}
	}
	good := in("2026-04-29", "125", "U1234567", inst)
	for name, c := range map[string]struct {
		ins  []planIn
		want int // index paired, -1 none
	}{
		"settlement day":    {[]planIn{good}, 0},
		"other account":     {[]planIn{in("2026-04-29", "125", "U7654321", inst)}, -1},
		"other quantity":    {[]planIn{in("2026-04-29", "126", "U1234567", inst)}, -1},
		"other security":    {[]planIn{in("2026-04-29", "125", "U1234567", other)}, -1},
		"too late":          {[]planIn{in("2026-06-13", "125", "U1234567", inst)}, -1},
		"near execution":    {[]planIn{in("2026-05-05", "125", "", inst)}, 0},
		"nearest of two":    {[]planIn{in("2026-06-03", "125", "U1234567", inst), good}, 1},
		"before the window": {[]planIn{in("2026-03-31", "125", "U1234567", inst)}, -1},
	} {
		pairs := pairPlanTransfers([]planOut{out}, c.ins)
		switch {
		case c.want < 0 && len(pairs) != 0, c.want >= 0 && (len(pairs) != 1 || pairs[0][1] != c.ins[c.want].id):
			t.Errorf("%s: %v", name, pairs)
		}
	}
}

func TestLotNotice(t *testing.T) {
	src := uuid.New()
	inherited := []TransferLot{{AcquiredOn: eqpDay("2026-02-28"), Quantity: d("125"), CostKnown: true, CostEUR: d("7500"), InheritedFrom: &src}}
	own := func(cost string) Event {
		return Event{ID: uuid.New(), Quantity: d("125"), Lots: []TransferLot{{AcquiredOn: eqpDay("2026-02-27"), Quantity: d("125"),
			CostKnown: true, CostEUR: d(cost)}}}
	}
	if _, ok := lotNotice(own("7575"), inherited); ok {
		t.Error("1 % off reported")
	}
	n, ok := lotNotice(own("7000"), inherited)
	if !ok || !n.OwnCost.Equal(d("7000")) || !n.VestCost.Equal(d("7500")) || !n.OwnFrom.Equal(eqpDay("2026-02-27")) ||
		!n.VestTo.Equal(eqpDay("2026-02-28")) {
		t.Errorf("notice %+v %v", n, ok)
	}
	if _, ok := lotNotice(own("7000"), nil); ok {
		t.Error("notice without inherited lots")
	}
}

// «По годам»: a vest is its own flow (gross value at vest), not a transfer; its sell to cover is a
// sale at the value at vest (no gain) counted under the vest only, not in Sold (its proceeds paid
// the wage tax); withheld shares lower what the vest delivered. An ordinary sale stays in Sold.
func TestLedgerVestFlows(t *testing.T) {
	plan := Account{ID: uuid.New(), Broker: BrokerEquatePlus, Label: "Plan"}
	vest := ev(KindTransferIn, stockU, "2026-02-28", "225", "13500", "")
	vest.Source, vest.SourceID = SourceEquatePlus, "vest:alloc:x"
	stc := ev(KindSell, stockU, "2026-02-28", "100", "6000", "")
	stc.Source, stc.SourceID = SourceEquatePlus, "sell_to_cover:alloc:x"
	out := ev(KindTransferOut, stockU, "2026-04-14", "100", "0", "")
	out.Source, out.SourceID = SourcePDF, "transfer_out:T1"
	vest2 := ev(KindTransferIn, stockU, "2026-05-31", "180", "18000", "")
	vest2.Source, vest2.SourceID = SourcePDF, "vest:pdf:y"
	held := ev(KindTransferOut, stockU, "2026-05-31", "30", "0", "")
	held.Source, held.SourceID = SourceEquatePlus, WithholdSourcePrefix+"y"
	sale := ev(KindSell, stockU, "2026-06-15", "20", "1320", "") // 20 of the February lot (60 €) at 66 €
	sale.Source, sale.SourceID = SourceEquatePlus, "sale:S1"
	l := Replay(plan, []Event{vest, stc, out, vest2, held, sale}, PriceBook{}, day("2026-11-20"))
	y := l.Year(2026)
	eqDec(t, "vested", y.Vests.Value, "31500")
	eqDec(t, "sold to cover", y.Vests.SoldToCover, "6000")
	eqDec(t, "withheld", y.Vests.Withheld, "3000")
	eqDec(t, "sold: the ordinary sale only", y.Sold, "1320")
	if y.Vests.Count != 2 {
		t.Errorf("count %d", y.Vests.Count)
	}
	tf := y.Transfers(nil)
	if tf.InCount != 0 || tf.OutCount != 1 || !tf.Out.Equal(d("6000")) {
		t.Errorf("transfers %+v", tf)
	}
	eqDec(t, "no gain on the sell to cover, 120 on the sale", y.StockGains.Sub(y.StockLosses), "120")
	// What came in (buys − sales + transfers in − out + vests − sold − withheld for the tax): only
	// the net vests are new money. The 150 shares left of May's vest cost 15 000; the sale's 120
	// gain is not new money: (225 − 100) × 60 − 100 × 60 − 1 320 + (180 − 30) × 100.
	in := y.Bought.Sub(y.Sold).Add(tf.In).Sub(tf.Out).Add(y.Vests.Value).Sub(y.Vests.SoldToCover).Sub(y.Vests.Withheld)
	eqDec(t, "new money", in, "15180")
}

// A December vest sold to cover in January: the vest's year has the gross vest, the next year the
// sale under the vest only — never in Sold, so neither year looks like a withdrawal.
func TestLedgerVestSoldToCoverNextYear(t *testing.T) {
	plan := Account{ID: uuid.New(), Broker: BrokerEquatePlus, Label: "Plan"}
	vest := ev(KindTransferIn, stockU, "2025-12-31", "225", "13500", "")
	vest.Source, vest.SourceID = SourceEquatePlus, "vest:alloc:d"
	stc := ev(KindSell, stockU, "2026-01-02", "100", "6000", "")
	stc.Source, stc.SourceID = SourceEquatePlus, "sell_to_cover:alloc:d"
	l := Replay(plan, []Event{vest, stc}, PriceBook{}, day("2026-11-20"))
	y0, y1 := l.Year(2025), l.Year(2026)
	eqDec(t, "vested 2025", y0.Vests.Value, "13500")
	eqDec(t, "sold to cover 2025", y0.Vests.SoldToCover, "0")
	eqDec(t, "vested 2026", y1.Vests.Value, "0")
	eqDec(t, "sold to cover 2026", y1.Vests.SoldToCover, "6000")
	eqDec(t, "sold 2026", y1.Sold, "0")
	eqDec(t, "no gain", y1.StockGains.Sub(y1.StockLosses), "0")
}

// textDocs is fakeDocs that also reads a scripted text layer (PDFTextReader).
type textDocs struct {
	*fakeDocs
	texts []string
}

func (t *textDocs) PDFPageTexts(context.Context, []byte) ([]string, error) { return t.texts, nil }

// ibkrTransferIn books an IBKR transfer_in of the employer's shares as the reconciliation does.
func (f *fixture) ibkrTransferIn(t *testing.T, sc scope.Scope, ref, date, qty, amountEUR string) (Account, uuid.UUID) {
	t.Helper()
	var acct Account
	var id uuid.UUID
	err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		a, _, err := ensureAccount(ctx, tx, sc, newAccount{broker: BrokerIBKR, ref: ref, label: "IBKR " + ref})
		if err != nil {
			return err
		}
		acct = a
		imp, err := insertImport(ctx, tx, sc, a.Visibility, &a.ID, SourceIBKR, ImportRunning, "", nil)
		if err != nil {
			return err
		}
		b := Batch{Broker: BrokerIBKR, BaseCurrency: "EUR"}
		b.AddInstrument(InstrumentInfo{ISIN: eqpISIN, Name: "EXAMPLE WIDGETS INC", Currency: "USD", Kind: InstrumentStock})
		b.Events = append(b.Events, NewEvent{ISIN: eqpISIN, Kind: KindTransferIn, TradeDate: eqpDay(date), Quantity: d(qty),
			Currency: "EUR", Amount: d(amountEUR), FXRate: d("1"), AmountEUR: d(amountEUR), SourceID: "reconcile:" + date,
			Description: "Units received without a trade (reconciled with IBKR open positions)"})
		if _, err := f.svc.apply(ctx, tx, sc, a, b, imp, SourceIBKR, nil, "ingest"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id FROM broker_events WHERE account_id = $1 AND kind = 'transfer_in'`, a.ID).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return acct, id
}

// The owner's year: three vests from allocations downloads, matched to the payslips; the February
// shares left for IBKR (confirmation PDF), where the owner had entered lots; May and August stay at
// the plan.
func TestImportEquatePlusAllocations(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{
		{PersonID: a.UserID, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU,
			Amount: d("13905"), SoldToCover: dp2("6000")},
		{PersonID: a.UserID, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-06-01"), Kind: payrollport.EquityRSU,
			Amount: d("18000"), SoldToCover: dp2("8000")},
		{PersonID: a.UserID, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-09-01"), Kind: payrollport.EquityRSU,
			Amount: d("15000")},
	}})
	docs := &textDocs{fakeDocs: f.docs}
	f.svc.docs = docs

	// IBKR booked the February shares at the market value; the owner entered the vest as their lot.
	ibkr, trIn := f.ibkrTransferIn(t, a, "U1234567", "2026-04-28", "125", "10000")
	if _, err := f.svc.SetTransferLots(ctx, a, trIn, []LotInput{{AcquiredOn: eqpDay("2026-02-28"), Quantity: d("125"),
		Total: dp("7000")}}); err != nil {
		t.Fatal(err)
	}

	// February: the day from the owner's lots, the tax sold to cover.
	february := allocVest("66.0000", "US$ 6,600.00", "135", "90")
	pv, err := f.svc.PreviewEquatePlusCSV(ctx, a, ImportFile{Data: february})
	if err != nil || pv.Vest == nil || pv.Vest.Match == nil || pv.Vest.DateSource != DateLots || pv.Vest.TaxPaid != TaxPaidSold ||
		pv.Vest.ISIN != eqpISIN || !pv.Vest.SoldShares.Equal(d("100")) || len(pv.Events) != 2 || pv.Events[0].Status != PreviewNew {
		t.Fatalf("february preview %+v %v", pv.Vest, err)
	}
	if !slicesContains(pv.Vest.Notes, "vest_value_differs") {
		t.Errorf("february notes %v", pv.Vest.Notes)
	}
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations.csv", Data: february})
	if err != nil || im.Added != 2 || im.Details.Vest == nil || im.Details.Vest.Month != "2026-03" || im.Details.Vest.Date != "2026-02-28" {
		t.Fatalf("february import %+v %v", im, err)
	}
	again, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Filename: "Allocations.csv", Data: february})
	if err != nil || again.Added != 0 || again.Duplicates != 2 {
		t.Fatalf("february again %+v %v", again, err)
	}

	// May: the day follows February's (the month end before the payslip month) but must be confirmed.
	may := allocVest("120.0000", "US$ 9,600.00", "180")
	pv, err = f.svc.PreviewEquatePlusCSV(ctx, a, ImportFile{Data: may})
	if err != nil || pv.Vest.DateSource != DatePattern || pv.Vest.Date == nil || !pv.Vest.Date.Equal(eqpDay("2026-05-31")) || len(pv.Events) != 2 {
		t.Fatalf("may preview %+v %v", pv.Vest, err)
	}
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: may}); !errors.Is(err, ErrVestDate) {
		t.Fatalf("may without the day: %v", err)
	}
	md := eqpDay("2026-05-31")
	if im, err = f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: may, Date: &md}); err != nil || im.Added != 2 {
		t.Fatalf("may %+v %v", im, err)
	}

	// August: the payslip took the tax from the wage, so every share stayed.
	august := allocVest("120.0000", "US$ 7,200.00", "150")
	ad := eqpDay("2026-08-31")
	im, err = f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: august, Date: &ad})
	if err != nil || im.Added != 1 || im.Details.Vest.TaxPaid != TaxPaidPayroll || !slicesContains(im.Details.Notes, "tax_from_payroll") {
		t.Fatalf("august %+v %v", im, err)
	}

	// A file no payslip vest explains is refused without the day, the ISIN and the tax.
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("10.0000", "US$ 100.00", "10")}); !errors.Is(err, ErrVestUnmatched) {
		t.Errorf("unmatched: %v", err)
	}

	// The confirmation of transfer: booked at once and linked to the IBKR transfer; the owner's lots
	// stay, and the position says they differ from the vest's.
	docs.texts = confirmationText("U1234567")
	pdf, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "confirmation.pdf", Data: []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")})
	if err != nil || pdf.Status != ImportDone || pdf.Added != 1 || pdf.Details.Linked != 1 || pdf.Details.Transfer == nil ||
		pdf.Details.Transfer.Receiving != "IBKR U1234567" || pdf.Source != SourcePDF || pdf.DocumentID == nil {
		t.Fatalf("confirmation %+v %v", pdf, err)
	}
	ev, err := f.svc.Transfer(ctx, a, trIn)
	if err != nil || ev.Linked == nil || !ev.HasUserLots() || !ev.Lots[0].CostEUR.Equal(d("7000")) {
		t.Fatalf("ibkr transfer %+v %v", ev, err)
	}
	// The API offers the owner to remove their lots (the drawer's «взять вестинг»).
	if v := transferAPI(ev, a); !ev.FromPlan || v.Editable || !v.Internal || v.FromPlan == nil || !*v.FromPlan {
		t.Errorf("transfer api from_plan %+v", v)
	}
	ps, err := f.svc.Positions(ctx, a, ListAll, nil)
	if err != nil || len(ps) != 2 {
		t.Fatalf("positions %+v %v", ps, err)
	}
	for _, p := range ps {
		switch p.Broker {
		case BrokerEquatePlus:
			// 225 − 100 − 125 (February) + 180 − 80 (May) + 150 (August).
			eqDec(t, "plan shares", p.Quantity, "250")
			eqDec(t, "plan cost", p.CostEUR, "25000") // 100 × 100 + 150 × 100 (the payslips' value per share)
			if len(p.LotNotices) != 0 {
				t.Errorf("plan notices %+v", p.LotNotices)
			}
		case BrokerIBKR:
			eqDec(t, "ibkr cost (the owner's lots)", p.CostEUR, "7000")
			// 125 × 61.80: the March payslip's value per share (13 905 € over 225 shares), not the
			// plan's 60 € at the ECB rate.
			if len(p.LotNotices) != 1 || !p.LotNotices[0].VestCost.Equal(d("7725")) {
				t.Errorf("ibkr notices %+v", p.LotNotices)
			}
		}
	}
	// The owner may still change their lots on a transfer from the plan; matching ones end the notice.
	if _, err := f.svc.SetTransferLots(ctx, a, trIn, []LotInput{{AcquiredOn: eqpDay("2026-02-28"), Quantity: d("125"),
		Total: dp("7725")}}); err != nil {
		t.Fatal(err)
	}
	ps, _ = f.svc.Positions(ctx, a, ListAll, &ibkr.ID)
	if len(ps) != 1 || len(ps[0].LotNotices) != 0 {
		t.Errorf("notices after matching lots %+v", ps)
	}
	// Removing them: the IBKR lots follow the plan's vest (inherited), not IBKR's market value.
	if _, err := f.svc.DeleteTransferLots(ctx, a, trIn); err != nil {
		t.Fatal(err)
	}
	ev, _ = f.svc.Transfer(ctx, a, trIn)
	if len(ev.Lots) != 1 || !ev.Lots[0].Inherited() || !ev.Lots[0].CostEUR.Equal(d("7725")) || !ev.Lots[0].AcquiredOn.Equal(eqpDay("2026-02-28")) {
		t.Fatalf("inherited lots %+v", ev.Lots)
	}

	// The transfer's allocations download repeats the confirmation: nothing new.
	tim, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: []byte(allocTransfer)})
	if err != nil || tim.Added != 0 || tim.Duplicates != 1 || !slicesContains(tim.Details.Notes, "transfer_already_booked") {
		t.Fatalf("transfer allocations %+v %v", tim, err)
	}

	// «По годам»: the vests in their own column at the payslips' value, the move to IBKR netted out;
	// February's sell-to-cover sold at the plan's 60 € what the payslip valued at 61.80 €: 100 × −1.80.
	yr, err := f.svc.Years(ctx, a, ListAll)
	if err != nil || len(yr.Rows) == 0 || yr.Rows[0].Year != 2026 {
		t.Fatalf("years %+v %v", yr, err)
	}
	r := yr.Rows[0]
	eqDec(t, "vested", r.Vests.Value, "46905")
	eqDec(t, "sold to cover", r.Vests.SoldToCover, "14000")
	eqDec(t, "sold: no sell-to-cover", r.Sold, "0")
	eqDec(t, "realized", r.Realized, "-180")
	if r.Vests.Count != 3 || r.Transfers.InCount != 0 || r.Transfers.OutCount != 0 {
		t.Errorf("row %+v", r)
	}

	// The spouse sees neither the plan account nor its shares (private by default).
	accts, err := f.svc.ListAccounts(ctx, b, ListAll)
	if err != nil || len(accts) != 0 {
		t.Errorf("spouse accounts %+v %v", accts, err)
	}
	if ps, err := f.svc.Positions(ctx, b, ListAll, nil); err != nil || len(ps) != 0 {
		t.Errorf("spouse positions %+v %v", ps, err)
	}
	// The spouse has no payslip vests of their own: the owner's never match their upload.
	if pvb, err := f.svc.PreviewEquatePlusCSV(ctx, b, ImportFile{Data: february}); err != nil || pvb.Vest.Match != nil {
		t.Errorf("spouse preview %+v %v", pvb.Vest, err)
	}
}

// Without lots of the owner the IBKR side takes the plan's at once; a transfer allocations download
// without a confirmation is dated by the IBKR transfer.
func TestPlanTransferInheritsVestLots(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{
		{PersonID: a.UserID, PayslipID: uuid.New(), Employer: "Example Widgets GmbH", Period: eqpDay("2026-03-01"), Kind: payrollport.EquityRSU,
			Amount: d("13500"), SoldToCover: dp2("6000")}}})
	_, trIn := f.ibkrTransferIn(t, a, "U1234567", "2026-04-28", "125", "10000")
	vd := eqpDay("2026-02-28")
	if _, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: allocVest("66.0000", "US$ 6,600.00", "225"), Date: &vd}); err != nil {
		t.Fatal(err)
	}
	pv, err := f.svc.PreviewEquatePlusCSV(ctx, a, ImportFile{Data: []byte(allocTransfer)})
	if err != nil || pv.Transfer == nil || pv.Transfer.DateSource != DateBroker || pv.Transfer.ISIN != eqpISIN ||
		pv.Transfer.Receiving == nil || len(pv.Events) != 1 {
		t.Fatalf("preview %+v %v", pv.Transfer, err)
	}
	im, err := f.svc.ImportEquatePlusCSV(ctx, a, ImportFile{Data: []byte(allocTransfer)})
	if err != nil || im.Added != 1 || im.Details.Linked != 1 {
		t.Fatalf("import %+v %v", im, err)
	}
	ev, _ := f.svc.Transfer(ctx, a, trIn)
	if len(ev.Lots) != 1 || !ev.Lots[0].Inherited() || !ev.Lots[0].CostEUR.Equal(d("7500")) {
		t.Fatalf("lots %+v", ev.Lots)
	}
	// The confirmation of the same transfer uploaded after the CSV adds nothing.
	docs := &textDocs{fakeDocs: f.docs, texts: confirmationText("U1234567")}
	f.svc.docs = docs
	pdf, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "confirmation.pdf", Data: []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\n")})
	if err != nil || pdf.Status != ImportDone || pdf.Added != 0 || pdf.Duplicates != 1 ||
		!slicesContains(pdf.Details.Notes, "transfer_already_booked") || slicesContains(pdf.Details.Notes, "transfer_not_received") {
		t.Fatalf("confirmation after the CSV %+v %v", pdf, err)
	}
	// The confirmation's execution day replaces the receiving broker's the download was dated by;
	// the pair stays linked.
	for _, e := range f.planRows(t, *im.AccountID) {
		if e.Kind == KindTransferOut && (!e.TradeDate.Equal(eqpDay("2026-04-14")) || !e.Linked || e.Raw["settlement_date"] != "2026-04-28") {
			t.Errorf("transfer after the confirmation %+v", e)
		}
	}
	yr, _ := f.svc.Years(ctx, a, ListAll)
	if r := yr.Rows[0]; r.Transfers.InCount != 0 || r.Transfers.OutCount != 0 || !r.Vests.Value.Equal(d("13500")) {
		t.Errorf("years %+v", r)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestVestProblems(t *testing.T) {
	for err, code := range map[error]string{ErrVestDate: "vest_date_required", ErrVestUnmatched: "vest_unmatched"} {
		pr, ok := errProblem(err)
		if !ok || pr.status != 422 || pr.body.Code == nil || *pr.body.Code != code {
			t.Errorf("%v: %+v", err, pr)
		}
	}
}
