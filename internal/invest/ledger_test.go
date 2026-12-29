package invest

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func eqDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(d(want)) {
		t.Errorf("%s = %s, want %s", what, got.String(), want)
	}
}

var (
	stockX = &Instrument{ID: uuid.New(), ISIN: "DE000BASF111", Name: "BASF", Kind: InstrumentStock}
	stockU = &Instrument{ID: uuid.New(), ISIN: "US0378331005", Name: "Apple", Kind: InstrumentStock}
	etfW   = &Instrument{ID: uuid.New(), ISIN: "IE00BK5BQT80", Name: "FTSE All-World", Kind: InstrumentETF, FundCategory: port.Aktienfonds}
	etfM   = &Instrument{ID: uuid.New(), ISIN: "LU0000000001", Name: "Mixed", Kind: InstrumentFund, FundCategory: port.Mischfonds}
	bondB  = &Instrument{ID: uuid.New(), ISIN: "DE0001102580", Name: "Bund", Kind: InstrumentBond}
)

func ev(kind EventKind, inst *Instrument, date, qty, amountEUR, feeEUR string) Event {
	e := Event{ID: uuid.New(), Kind: kind, Instrument: inst, TradeDate: day(date), AmountEUR: d(amountEUR)}
	if qty != "" {
		e.Quantity = d(qty)
	}
	if feeEUR != "" {
		e.FeeEUR = d(feeEUR)
	}
	return e
}

var foreign = Account{ID: uuid.New(), Broker: BrokerIBKR, Label: "IBKR", Domestic: false}
var domestic = Account{ID: uuid.New(), Broker: BrokerTradeRepublic, Label: "TR", Domestic: true}

func TestFIFOPots(t *testing.T) {
	evs := []Event{
		ev(KindBuy, stockX, "2025-03-01", "10", "-1000", "1"),  // 100.10 / unit
		ev(KindBuy, stockX, "2025-06-01", "10", "-1200", "1"),  // 120.10 / unit
		ev(KindSell, stockX, "2026-02-01", "15", "1650", "1"),  // proceeds 1649; cost 1001 + 600.50
		ev(KindBuy, bondB, "2026-01-10", "1", "-1000", ""),     //
		ev(KindSell, bondB, "2026-03-10", "1", "980", ""),      // other loss 20
		ev(KindBuy, stockU, "2026-01-05", "5", "-900", ""),     //
		ev(KindSell, stockU, "2026-04-05", "5", "800", "0.50"), // stock loss 100.50
	}
	l := Replay(domestic, evs, PriceBook{}, day("2026-11-20"))
	y := l.Year(2026)
	eqDec(t, "stock gains", y.StockGains, "47.5") // 1649 − 1601.5
	eqDec(t, "stock losses", y.StockLosses, "100.5")
	eqDec(t, "other losses", y.OtherLosses, "20")
	eqDec(t, "realized", y.Realized(), "-73")
	ps := l.Positions()
	if len(ps) != 1 || ps[0].Instrument.ISIN != stockX.ISIN {
		t.Fatalf("positions = %+v", ps)
	}
	eqDec(t, "remaining qty", ps[0].Quantity, "5")
	eqDec(t, "remaining cost", ps[0].CostEUR, "600.5") // 5 × 120.10 from the second lot
	if ps[0].PriceSource != "trade" {
		t.Errorf("price source = %q", ps[0].PriceSource)
	}
	eqDec(t, "last trade price", *ps[0].PriceEUR, "110")
}

func TestOversoldAndSplit(t *testing.T) {
	evs := []Event{
		ev(KindBuy, stockX, "2026-01-02", "10", "-1000", ""),
		{ID: uuid.New(), Kind: KindCorporateAction, Instrument: stockX, TradeDate: day("2026-02-01"), Quantity: d("10")}, // 2:1 split
		ev(KindSell, stockX, "2026-03-01", "25", "1500", ""),
		{ID: uuid.New(), Kind: KindCorporateAction, Instrument: bondB, TradeDate: day("2026-03-02"), Quantity: d("1")},
	}
	l := Replay(foreign, evs, PriceBook{}, day("2026-11-20"))
	y := l.Year(2026)
	// 20 units at 50 after the split cost 1000; 5 more had no buy in the history.
	eqDec(t, "gain", y.StockGains, "500")
	want := []string{"corporate_action:DE0001102580", "oversold:DE000BASF111"}
	if got := y.Warnings(); !slices.Equal(got, want) {
		t.Errorf("warnings = %v, want %v", got, want)
	}
}

func TestVorabpauschalePerUnit(t *testing.T) {
	tests := []struct {
		name                    string
		start, end, dist, basis string
		want                    string
	}{
		// 100 × 2.53 % × 0.7 = 1.771
		{"accumulating, rising", "100", "110", "0", "0.0253", "1.771"},
		// growth cap: only 1 € gained
		{"capped by gain", "100", "101", "0", "0.0253", "1"},
		{"falling price", "100", "90", "0", "0.0253", "0"},
		// distributions reduce it: 1.771 − 1 = 0.771
		{"distributing", "100", "110", "1", "0.0253", "0.771"},
		{"distribution above base", "100", "110", "2", "0.0253", "0"},
		// 2026 Basiszins 3.20 %: 100 × 0.032 × 0.7 = 2.24
		{"2026", "100", "120", "0", "0.032", "2.24"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eqDec(t, "vp", VorabpauschalePerUnit(d(tc.start), d(tc.end), d(tc.dist), d(tc.basis)), tc.want)
		})
	}
}

func TestAcquisitionFactor(t *testing.T) {
	tests := []struct {
		acquired string
		year     int
		want     string
	}{
		{"2024-05-10", 2025, "1"},
		{"2025-01-15", 2025, "1"},
		{"2025-03-31", 2025, "0.8333333333333333"}, // 10/12
		{"2025-12-01", 2025, "0.0833333333333333"}, // 1/12
	}
	for _, tc := range tests {
		got := acquisitionFactor(day(tc.acquired), tc.year)
		if !got.Round(16).Equal(d(tc.want)) {
			t.Errorf("%s/%d = %s, want %s", tc.acquired, tc.year, got, tc.want)
		}
	}
}

func TestVorabpauschaleInLedger(t *testing.T) {
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2024-12-31"), PriceEUR: d("100")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2025-12-30"), PriceEUR: d("110")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-05-02"), PriceEUR: d("125")})
	evs := []Event{
		ev(KindBuy, etfW, "2024-06-03", "10", "-950", ""),
		ev(KindBuy, etfW, "2025-04-10", "12", "-1200", ""), // 9/12 of the 2025 VP
		ev(KindSell, etfW, "2026-05-04", "10", "1250", ""),
	}
	l := Replay(foreign, evs, prices, day("2026-11-20"))
	// VP 2025 per unit 1.771: 10 × 1.771 + 12 × 1.771 × 0.75 = 17.71 + 15.939 = 33.649
	y26 := l.Year(2026)
	if len(y26.VP) != 1 || y26.VP[0].ForYear != 2025 {
		t.Fatalf("VP details = %+v", y26.VP)
	}
	eqDec(t, "vp amount", y26.VP[0].Amount, "33.65")
	lines := y26.Lines()
	if len(lines.Funds) != 1 || lines.Funds[0].Category != port.Aktienfonds {
		t.Fatalf("funds = %+v", lines.Funds)
	}
	f := lines.Funds[0]
	eqDec(t, "fund vp", f.Vorabpauschale, "33.65")
	// Sold the 2024 lot: 1250 − 950 − 10 × 1.771 (taxed VP) = 282.29
	eqDec(t, "sale result", f.SaleResult, "282.29")
	eqDec(t, "teilfreistellung", f.Teilfreistellung, "0.3")
	eqDec(t, "taxable", f.TaxableAfterExemption, "221.16") // (33.649 + 282.29) × 0.7
	// 2024 has no start price → no VP for 2024, a warning in tax year 2025.
	if w := l.Year(2025).Warnings(); !slices.Contains(w, "missing_price:IE00BK5BQT80:2024") {
		t.Errorf("2025 warnings = %v", w)
	}
}

func TestDomesticHasNoComputedVP(t *testing.T) {
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2024-12-31"), PriceEUR: d("100")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2025-12-31"), PriceEUR: d("110")})
	evs := []Event{
		ev(KindBuy, etfW, "2024-06-03", "10", "-950", ""),
		ev(KindVorabpauschale, etfW, "2026-01-02", "", "17.71", ""),
		{ID: uuid.New(), Kind: KindTax, TradeDate: day("2026-01-02"), AmountEUR: d("-3.27")},
	}
	l := Replay(domestic, evs, prices, day("2026-11-20"))
	y := l.Year(2026)
	if len(y.VP) != 0 {
		t.Fatalf("domestic broker got a computed VP: %+v", y.VP)
	}
	eqDec(t, "reported vp", y.Lines().Funds[0].Vorabpauschale, "17.71")
	w := y.Withheld()
	eqDec(t, "withheld", w.Total, "3.27")
	if w.Split {
		t.Error("a total without KapESt/Soli/KiSt must not be reported as split")
	}
}

func TestDividendsAndQuellensteuer(t *testing.T) {
	evs := []Event{
		ev(KindBuy, stockU, "2025-01-05", "10", "-1500", ""),
		ev(KindDividend, stockU, "2026-02-15", "", "100", ""),
		ev(KindWithholding, stockU, "2026-02-15", "", "-30", ""), // 30 % US without W-8BEN: 15 creditable
		ev(KindDividend, etfM, "2026-03-01", "", "40", ""),       // fund distribution: KAP-INV
		ev(KindWithholding, etfM, "2026-03-01", "", "-4", ""),    // not creditable
		ev(KindInterest, nil, "2026-03-31", "", "12.5", ""),
		ev(KindInterest, nil, "2026-04-30", "", "-3", ""), // paid interest: not deductible
	}
	y := Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	eqDec(t, "dividends", y.Dividends, "100")
	eqDec(t, "interest", y.Interest, "12.5")
	eqDec(t, "foreign tax paid", y.ForeignTaxPaid, "34")
	eqDec(t, "creditable", y.ForeignTaxCreditable, "15")
	f := y.Lines().Funds
	if len(f) != 1 || f[0].Category != port.Mischfonds {
		t.Fatalf("funds = %+v", f)
	}
	eqDec(t, "distributions", f[0].Distributions, "40")
	eqDec(t, "mischfonds taxable", f[0].TaxableAfterExemption, "34") // 40 × 0.85
	if len(y.Evidence) != 6 {                                        // the 2025 buy belongs to 2025
		t.Errorf("evidence = %d events", len(y.Evidence))
	}
}

func TestTeilfreistellungRates(t *testing.T) {
	tests := []struct {
		in   Instrument
		want string
	}{
		{Instrument{Kind: InstrumentETF, FundCategory: port.Aktienfonds}, "0.3"},
		{Instrument{Kind: InstrumentFund, FundCategory: port.Mischfonds}, "0.15"},
		{Instrument{Kind: InstrumentFund, FundCategory: port.Immobilienfonds}, "0.6"},
		{Instrument{Kind: InstrumentFund, FundCategory: port.AuslandsImmobilienfond}, "0.8"},
		{Instrument{Kind: InstrumentETF, FundCategory: port.SonstigerFonds}, "0"},
		{Instrument{Kind: InstrumentETF}, "0"},
		{Instrument{Kind: InstrumentStock, FundCategory: port.Aktienfonds}, "0"},
	}
	for _, tc := range tests {
		eqDec(t, string(tc.in.Kind)+"/"+string(tc.in.FundCategory), tc.in.Teilfreistellung(), tc.want)
	}
}

func TestTaxableEstimateAndSplitWithholding(t *testing.T) {
	kap, soli := d("-26.38"), d("-1.45")
	evs := []Event{
		ev(KindBuy, stockX, "2026-01-02", "10", "-1000", ""),
		ev(KindSell, stockX, "2026-02-02", "10", "800", ""), // share loss 200
		{ID: uuid.New(), Kind: KindDividend, Instrument: stockX, TradeDate: day("2026-03-02"), AmountEUR: d("300"),
			TaxEUR: d("-27.83"), KapEStEUR: &kap, SoliEUR: &soli},
	}
	y := Replay(domestic, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	// Share losses never offset dividends.
	eqDec(t, "taxable", y.TaxableEstimate(), "300")
	w := y.Withheld()
	if !w.Split {
		t.Error("withholding with KapESt/Soli must be split")
	}
	eqDec(t, "kapest", w.KapESt, "26.38")
	eqDec(t, "soli", w.Soli, "1.45")
	eqDec(t, "total", w.Total, "27.83")
}

func TestValidISIN(t *testing.T) {
	for isin, want := range map[string]bool{
		"US0378331005": true, "IE00BK5BQT80": true, "DE0001102580": true, "IE00BKM4GZ66": true,
		"US0378331006": false, "us0378331005": false, "US037833100": false, "": false,
	} {
		if got := ValidISIN(isin); got != want {
			t.Errorf("ValidISIN(%q) = %v", isin, got)
		}
	}
}

func TestPortHelpers(t *testing.T) {
	a := port.AccountIncome{Lines: port.Lines{Dividends: d("100"), StockGains: d("50"), StockLosses: d("80"),
		Funds: []port.FundLines{{Distributions: d("10"), Vorabpauschale: d("5"), SaleResult: d("-3")}}}}
	eqDec(t, "net KAP", a.NetKAP(), "100")
	eqDec(t, "stock losses left", a.StockLossesLeft(), "30")
	eqDec(t, "fund gross", a.FundGross(), "12")
	a.Statement = &port.Statement{CapitalIncome: d("77"), StockLosses: d("9")}
	eqDec(t, "statement net", a.NetKAP(), "77")
	eqDec(t, "statement losses", a.StockLossesLeft(), "9")
}

// A value on a date carries its origin: every position marked within the price window is a broker
// mark, a position valued by its own recent trade makes it computed, and a position without a price
// of the day or the days just before it, an account with unknown cash and a day before the first
// event are unknown. The figures are valueAccount's for the day.
func TestValueAt(t *testing.T) {
	a := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerIBKR, Label: "IBKR"}
	evs := []Event{
		ev(KindDeposit, nil, "2026-08-04", "", "1500.00", "0"),
		ev(KindBuy, etfW, "2026-08-05", "10", "-1000.00", "1.00"),
		ev(KindTransferIn, stockX, "2026-09-10", "2", "300.00", "0"),
	}
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-08-14"), PriceEUR: d("110")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-09-30"), PriceEUR: d("120")})
	prices.Add(stockX.ID, PriceMark{AsOf: day("2026-09-29"), PriceEUR: d("160")})
	cases := []struct {
		on, origin, reason string
		value              string
	}{
		{"2026-08-01", port.ValueUnknown, port.ReasonNoEvents, "0"},
		{"2026-08-05", port.ValueComputed, "", "1499.00"},                     // the ETF at its own trade of the day
		{"2026-08-20", port.ValueComputed, "", "1599.00"},                     // marked six days before, but cash
		{"2026-09-05", port.ValueUnknown, port.ReasonPriceMissing, "1599.00"}, // the mark is 22 days old
		{"2026-09-30", port.ValueComputed, "", "2019.00"},                     // both marked, and the cash
	}
	for _, c := range cases {
		v := valueAt(a, evs, prices, day(c.on))
		if v.Origin != c.origin || v.Reason != c.reason || !v.Value().Equal(d(c.value)) || !v.Day.Equal(day(c.on)) {
			t.Errorf("%s: %s/%s %s, want %s/%s %s", c.on, v.Origin, v.Reason, v.Value(), c.origin, c.reason, c.value)
		}
		if vs := valueAccount(a, evs, prices, []time.Time{day(c.on)}); len(vs) == 1 && (!vs[0].Securities.Equal(v.Securities) ||
			!vs[0].Cash.Equal(v.Cash)) {
			t.Errorf("%s: figures differ from valueAccount's", c.on)
		}
		if v.Known() != (c.origin != port.ValueUnknown) {
			t.Errorf("%s: known %v", c.on, v.Known())
		}
	}
	// Units that arrived by transfer move no cash: marked, it is a broker mark.
	depot := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerIBKR, Label: "Depot"}
	if v := valueAt(depot, evs[2:], prices, day("2026-09-30")); v.Origin != port.ValueBrokerMark || !v.Value().Equal(d("320.00")) {
		t.Errorf("transferred units: %s %s", v.Origin, v.Value())
	}
	// A mark inside the window that is older than the position's own trade: valueAccount values the
	// position at the trade, so the value is computed, not a broker mark (a share plan holds no cash).
	plan := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerEquatePlus, Label: "Plan"}
	marks := PriceBook{}
	marks.Add(etfW.ID, PriceMark{AsOf: day("2026-09-25"), PriceEUR: d("105")})
	bought := []Event{ev(KindBuy, etfW, "2026-09-28", "10", "-1000.00", "")}
	if v := valueAt(plan, bought, marks, day("2026-09-29")); v.Origin != port.ValueComputed || !v.Value().Equal(d("1000.00")) {
		t.Errorf("a mark older than the trade: %s %s", v.Origin, v.Value())
	}
	if v := valueAt(plan, bought, marks, day("2026-09-27")); v.Origin != port.ValueUnknown || v.Reason != port.ReasonNoEvents {
		t.Errorf("before the trade: %s/%s", v.Origin, v.Reason)
	}
	marks.Add(etfW.ID, PriceMark{AsOf: day("2026-09-29"), PriceEUR: d("110")})
	if v := valueAt(plan, bought, marks, day("2026-09-29")); v.Origin != port.ValueBrokerMark || !v.Value().Equal(d("1100.00")) {
		t.Errorf("a mark of the day: %s %s", v.Origin, v.Value())
	}
	tr := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerTradeRepublic, Label: "TR"}
	v := valueAt(tr, []Event{ev(KindBuy, etfW, "2026-09-28", "10", "-1000.00", "1.00")}, prices, day("2026-09-30"))
	if v.Origin != port.ValueUnknown || v.Reason != port.ReasonCashUnknown {
		t.Errorf("trades only: %s/%s", v.Origin, v.Reason)
	}
}

// The German capital-tax ledger's findings are kapchecks.go's: the loss certificates still to
// request and the Freistellungsauftrag plan of a year whose orders can still change, each private
// when an account behind it is.
func TestKapFindings(t *testing.T) {
	owner, acct := uuid.New(), uuid.New()
	due := day("2026-12-15")
	ci := port.CapitalIncome{Year: 2026,
		LossCertificates: []port.LossCertificateHint{
			{AccountID: acct, OwnerID: owner, Label: "Depot", Pot: "stock", Loss: d("800"), Offsettable: d("500"),
				TaxEffect: d("131.88"), Deadline: due, Visibility: "private"},
			{AccountID: uuid.New(), OwnerID: owner, Pot: "general", Deadline: due, DeadlinePassed: true, Visibility: "household"},
		},
		Exemption: &port.ExemptionPlan{Year: 2026, Allowance: d("2000"), Ordered: d("2400"), Used: d("1200"), OverAllowance: true,
			NeedsChange: true, Applicable: true, TaxOnUnused: d("52.75"), Visibility: "household"},
	}
	fs := kapFindings(ci)
	if len(fs) != 2 {
		t.Fatalf("findings %+v", fs)
	}
	lc := fs[0]
	if lc.Code != CheckLossCertificate || lc.Key != acct.String()+":stock" || !lc.Private || *lc.Person != owner ||
		!lc.Effect.Equal(d("131.88")) || !lc.Deadline.Equal(due) || lc.Params["offsettable_eur"] != "500.00" {
		t.Errorf("loss certificate %+v", lc)
	}
	ex := fs[1]
	if ex.Code != CheckExemptionOver || ex.Private || ex.Key != "2026" || !ex.Effect.Equal(d("52.75")) || ex.Params["ordered_eur"] != "2400.00" {
		t.Errorf("exemption %+v", ex)
	}
	for _, f := range fs {
		if !investtax.ValidCode(f.Code) {
			t.Errorf("code %q", f.Code)
		}
	}
	ci.Exemption.Applicable = false
	if fs := kapFindings(ci); len(fs) != 1 {
		t.Errorf("a past year's plan is advice for the record only: %+v", fs)
	}
	l := (&Service{}).CapitalTax()
	if l.Jurisdiction() != "DE" {
		t.Errorf("jurisdiction %q", l.Jurisdiction())
	}
	x, ok := l.(investtax.Extractor)
	if !ok {
		t.Fatal("the German ledger reads broker documents")
	}
	ext := x.Extraction()
	if ext.Task != PDFExtractionTask || string(ext.Schema) != string(PDFSchema) ||
		ext.Instructions(string(BrokerTradeRepublic)) != pdfInstructions(BrokerTradeRepublic) {
		t.Errorf("extraction %s", ext.Task)
	}
}

// Through the service: ValuationsAt has Valuations' figures for the day, every visible account
// once, and the other member reaches none of the owner's private accounts.
func TestValuationAtService(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	im, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "export.csv", Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []time.Time{day("2020-01-01"), day("2026-11-19"), day("2026-12-31")} {
		vs, err := f.svc.Valuations(ctx, a, []time.Time{on})
		if err != nil {
			t.Fatal(err)
		}
		at, err := f.svc.ValuationsAt(ctx, a, on)
		if err != nil || len(at) != 1 {
			t.Fatalf("%s: %+v %v", on.Format(time.DateOnly), at, err)
		}
		one, err := f.svc.ValuationAt(ctx, a, *im.AccountID, on)
		if err != nil || one.Origin != at[0].Origin || !one.Value().Equal(at[0].Value()) {
			t.Errorf("%s: one %+v, all %+v (%v)", on.Format(time.DateOnly), one, at[0], err)
		}
		switch {
		case len(vs) == 0:
			if at[0].Origin != port.ValueUnknown || at[0].Reason != port.ReasonNoEvents {
				t.Errorf("%s before the first event: %+v", on.Format(time.DateOnly), at[0])
			}
		case !vs[0].Securities.Equal(at[0].Securities) || !vs[0].Cash.Equal(at[0].Cash) || vs[0].CashUnknown != at[0].CashUnknown:
			t.Errorf("%s: Valuations %+v, ValuationsAt %+v", on.Format(time.DateOnly), vs[0], at[0])
		}
	}
	if _, err := f.svc.ValuationAt(ctx, b, *im.AccountID, day("2026-12-31")); !errors.Is(err, ErrNotFound) {
		t.Errorf("the other member: %v", err)
	}
	if vs, err := f.svc.ValuationsAt(ctx, b, day("2026-12-31")); err != nil || len(vs) != 0 {
		t.Errorf("the other member sees %+v %v", vs, err)
	}
}
