package ibkr

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func eqDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(d(want)) {
		t.Errorf("%s = %s, want %s", what, got.String(), want)
	}
}

// fixture is testdata/flex/<name>.xml.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "flex", name+".xml"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// report reads a response as invest's sync does: the statements, merged.
func report(data []byte) (invest.FlexReport, error) {
	sts, err := ReadStatements(data)
	if err != nil {
		return invest.FlexReport{}, err
	}
	return invest.MergeFlexStatements(sts), nil
}

func TestSourceReadsTheFeed(t *testing.T) {
	src := source(nil)
	if src.Broker != invest.BrokerIBKR || src.ReadFeed == nil {
		t.Fatalf("source = %+v", src)
	}
	sts, err := src.ReadFeed(fixture(t, "activity"))
	if err != nil || len(sts) != 1 || sts[0].AccountRef != "U1234567" {
		t.Fatalf("statements = %+v %v", sts, err)
	}
}

var update = flag.Bool("update", false, "rewrite invest's stand-ins (internal/invest/testdata/flex/*.json) from testdata/flex/*.xml")

// coreFixtures is where invest's tests read these statements: the core's tests import no plugin,
// so they read what ReadStatements reads from testdata/flex/<name>.xml as JSON.
const coreFixtures = "../../internal/invest/testdata/flex"

// TestCoreStandIns: each JSON file invest's tests read must stay what ReadStatements reads from the
// XML of the same name (go test ./plugins/ibkr -run TestCoreStandIns -update rewrites them), or
// invest's tests drift away from the reader.
func TestCoreStandIns(t *testing.T) {
	xmls, err := filepath.Glob(filepath.Join("testdata", "flex", "*.xml"))
	if err != nil || len(xmls) == 0 {
		t.Fatalf("fixtures %v %v", xmls, err)
	}
	for _, path := range xmls {
		name := strings.TrimSuffix(filepath.Base(path), ".xml")
		t.Run(name, func(t *testing.T) {
			sts, err := ReadStatements(fixture(t, name))
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.MarshalIndent(sts, "", " ")
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, '\n')
			out := filepath.Join(coreFixtures, name+".json")
			if *update {
				if err := os.WriteFile(out, got, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			raw, err := os.ReadFile(out)
			if err != nil {
				t.Fatalf("%v (go test ./plugins/ibkr -run TestCoreStandIns -update writes it)", err)
			}
			// Compare what both decode to, so a re-indented file still passes.
			var stand []invest.FlexStatement
			if err := json.Unmarshal(raw, &stand); err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(stand)
			mine, _ := json.Marshal(sts)
			if string(want) != string(mine) {
				t.Fatalf("%s is not what ReadStatements reads from %s (rerun with -update)", out, path)
			}
		})
	}
}

func TestParseFlex(t *testing.T) {
	r, err := report(fixture(t, "activity"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Batches) != 1 {
		t.Fatalf("batches = %d", len(r.Batches))
	}
	b := r.Batches[0]
	if b.AccountRef != "U1234567" || b.Broker != invest.BrokerIBKR || b.BaseCurrency != "EUR" {
		t.Errorf("account = %+v", b)
	}
	// ORDER rows repeat executions and SUMMARY cash rows repeat details: dropped silently; the FX
	// trade is skipped and counted.
	if b.Skipped != 1 {
		t.Errorf("skipped = %d", b.Skipped)
	}
	type row struct {
		kind  invest.EventKind
		isin  string
		date  string
		qty   string
		eur   string
		fee   string
		srcID string
	}
	want := []row{
		{invest.KindDeposit, "", "2025-03-01", "0", "5000", "0", "cash:6004"},
		{invest.KindBuy, "IE00BK5BQT80", "2025-03-10", "10", "-1000", "1.25", "trade:5001"},
		{invest.KindBuy, "US0378331005", "2025-04-01", "10", "-1800", "0.9", "trade:5002"},
		{invest.KindSell, "US0378331005", "2026-02-02", "5", "1012", "0.92", "trade:5003"},
		{invest.KindDividend, "US0378331005", "2026-02-15", "0", "2.3", "0", "cash:6001"},
		{invest.KindWithholding, "US0378331005", "2026-02-15", "0", "-0.35", "0", "cash:6002"},
		{invest.KindInterest, "", "2026-03-03", "0", "3.21", "0", "cash:6003"},
	}
	if len(b.Events) != len(want) {
		t.Fatalf("events = %d: %+v", len(b.Events), b.Events)
	}
	for i, w := range want {
		e := b.Events[i]
		if e.Kind != w.kind || e.ISIN != w.isin || e.TradeDate.Format(time.DateOnly) != w.date || !e.Quantity.Equal(d(w.qty)) ||
			!e.AmountEUR.Equal(d(w.eur)) || !e.FeeEUR.Equal(d(w.fee)) || e.SourceID != w.srcID {
			t.Errorf("event %d = %s %s %s q=%s eur=%s fee=%s id=%s, want %+v", i, e.Kind, e.ISIN, e.TradeDate.Format(time.DateOnly),
				e.Quantity, e.AmountEUR, e.FeeEUR, e.SourceID, w)
		}
	}
	if in := b.Instruments["IE00BK5BQT80"]; in.Kind != invest.InstrumentETF || in.Name != "VANGUARD FTSE ALL-WORLD ACC" {
		t.Errorf("etf = %+v", in)
	}
	if in := b.Instruments["US0378331005"]; in.Kind != invest.InstrumentStock || in.Symbol != "AAPL" {
		t.Errorf("stock = %+v", in)
	}
	if len(b.Prices) != 2 || !b.Prices[1].PriceEUR.Equal(d("213.9")) || b.Prices[1].AsOf.Format(time.DateOnly) != "2026-11-19" {
		t.Errorf("prices = %+v", b.Prices)
	}
}

func TestParseFlexErrors(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"not xml", "garbage", invest.ErrBadFile},
		{"usd base", `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U1"><AccountInformation currency="USD"/></FlexStatement></FlexStatements></FlexQueryResponse>`, invest.ErrBaseCurrency},
		{"usd trade without fx rate", `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U1"><AccountInformation currency="EUR"/><Trades>` +
			`<Trade currency="USD" assetCategory="STK" isin="US0378331005" transactionID="1" tradeDate="20250401" quantity="10" proceeds="-2000" levelOfDetail="EXECUTION"/>` +
			`</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`, invest.ErrMissingFX},
		{"usd dividend without fx rate", `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U1"><CashTransactions>` +
			`<CashTransaction currency="USD" type="Dividends" isin="US0378331005" transactionID="2" dateTime="20250515" amount="9.20" levelOfDetail="DETAIL"/>` +
			`</CashTransactions></FlexStatement></FlexStatements></FlexQueryResponse>`, invest.ErrMissingFX},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadStatements([]byte(tc.data)); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestParseFlexReportMultiDay(t *testing.T) {
	r, err := report(fixture(t, "daily"))
	if err != nil {
		t.Fatal(err)
	}
	st := r.Stats
	if st.Statements != 4 || !st.From.Equal(day("2026-08-04")) || !st.To.Equal(day("2026-08-06")) {
		t.Fatalf("stats = %+v", st)
	}
	if st.Trades.Read != 2 || st.Cash.Read != 2 || st.Positions != 5 {
		t.Errorf("section counts = %+v", st)
	}
	if len(r.Batches) != 1 {
		t.Fatalf("batches = %d, want one per account", len(r.Batches))
	}
	b := r.Batches[0]
	// The deposit and the buy appear twice across statements: one event each.
	if len(b.Events) != 2 || b.Events[0].Kind != invest.KindDeposit || b.Events[1].Kind != invest.KindBuy {
		t.Fatalf("events = %+v", b.Events)
	}
	eqDec(t, "deposit", b.Events[0].AmountEUR, "250")
	// One price per ISIN and day; the later statement of 2026-08-06 wins.
	if len(b.Prices) != 3 || st.Prices != 3 {
		t.Fatalf("prices = %+v", b.Prices)
	}
	for _, p := range b.Prices {
		if p.ISIN == "IE00BK5BQT80" {
			eqDec(t, "VWCE mark", p.PriceEUR, "102")
		}
		if p.ISIN == "US0378331005" && p.AsOf.Equal(day("2026-08-05")) {
			eqDec(t, "AAPL mark in EUR", p.PriceEUR, "82.08")
		}
	}
	if _, ok := b.Instruments["US0378331005"]; !ok {
		t.Error("a security known only from open positions must become an instrument")
	}
	snaps := r.Holdings["U7000001"]
	if len(snaps) != 3 || len(snaps[0].Positions) != 0 || !snaps[1].Positions["US0378331005"].Quantity.Equal(d("0.0063")) {
		t.Fatalf("snapshots = %+v", snaps)
	}
	if q := snaps[2].Positions["IE00BK5BQT80"].Quantity; !q.Equal(d("2")) {
		t.Errorf("LOT rows must not add to the SUMMARY quantity: %s", q)
	}
	// A response with no statements is an empty report, not an error.
	empty, err := report([]byte(`<FlexQueryResponse><FlexStatements count="0"></FlexStatements></FlexQueryResponse>`))
	if err != nil || empty.Stats.Statements != 0 || len(empty.Batches) != 0 {
		t.Errorf("empty = %+v %v", empty, err)
	}
}

func TestParseFlexOpenPositionLevels(t *testing.T) {
	wrap := func(rows string) []byte {
		return []byte(`<FlexQueryResponse><FlexStatements count="1">
<FlexStatement accountId="U7000001" fromDate="20261110" toDate="20261110" period="">
<AccountInformation accountId="U7000001" currency="EUR" />
<Trades /><CashTransactions /><CorporateActions /><OpenPositions>` + rows + `</OpenPositions></FlexStatement></FlexStatements></FlexQueryResponse>`)
	}
	const lot = `<OpenPosition currency="EUR" fxRateToBase="1" assetCategory="STK" symbol="VWCE" isin="IE00BK5BQT80" reportDate="20261110" position="%s" markPrice="101" costBasisMoney="%s" openDateTime="%s" levelOfDetail="LOT" />`
	t.Run("lot detail only: lots add up", func(t *testing.T) {
		r, err := report(wrap(fmt.Sprintf(lot, "1.5", "150", "20250102;100000") + fmt.Sprintf(lot, "0.5", "51", "20260301;100000")))
		if err != nil {
			t.Fatal(err)
		}
		sn := r.Holdings["U7000001"][0]
		p := sn.Positions["IE00BK5BQT80"]
		if sn.Unreadable || !p.Quantity.Equal(d("2")) || !p.CostMoney.Equal(d("201")) || !p.OpenDate.Equal(day("2025-01-02")) {
			t.Fatalf("snapshot = %+v", sn)
		}
		if len(r.Batches[0].Prices) != 1 || r.Stats.Positions != 1 {
			t.Errorf("prices = %+v stats = %+v", r.Batches[0].Prices, r.Stats)
		}
	})
	t.Run("a row without ISIN makes the day unreadable", func(t *testing.T) {
		r, err := report(wrap(`<OpenPosition currency="EUR" fxRateToBase="1" assetCategory="STK" symbol="VWCE" isin="" reportDate="20261110" position="2" markPrice="101" levelOfDetail="SUMMARY" />`))
		if err != nil {
			t.Fatal(err)
		}
		if sn := r.Holdings["U7000001"]; len(sn) != 1 || !sn[0].Unreadable || r.Stats.UnreadablePositions != 1 {
			t.Fatalf("snapshots = %+v stats = %+v", sn, r.Stats)
		}
	})
	t.Run("summary present: odd lot rows do not matter", func(t *testing.T) {
		r, err := report(wrap(`<OpenPosition currency="EUR" fxRateToBase="1" assetCategory="STK" symbol="VWCE" isin="IE00BK5BQT80" reportDate="20261110" position="2" markPrice="101" levelOfDetail="SUMMARY" />` +
			`<OpenPosition currency="EUR" fxRateToBase="1" assetCategory="STK" symbol="VWCE" isin="" reportDate="20261110" position="2" levelOfDetail="LOT" />`))
		if err != nil {
			t.Fatal(err)
		}
		sn := r.Holdings["U7000001"][0]
		if sn.Unreadable || !sn.Positions["IE00BK5BQT80"].Quantity.Equal(d("2")) {
			t.Fatalf("snapshot = %+v", sn)
		}
	})
}

func TestParseFlexMultiAccount(t *testing.T) {
	r, err := report(fixture(t, "multi"))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Batches) != 2 || r.Batches[0].AccountRef != "U1000001" || r.Batches[1].AccountRef != "U2000002" {
		t.Fatalf("batches = %+v", r.Batches)
	}
	if len(r.Holdings["U1000001"]) != 4 || len(r.Holdings["U2000002"]) != 4 {
		t.Fatalf("holdings = %+v", r.Holdings)
	}
	// Each account's snapshot is its own: never netted.
	if q := r.Holdings["U1000001"][2].Positions["DE0007164600"].Quantity; !q.Equal(d("4")) {
		t.Errorf("A SAP on 03-04 = %s", q)
	}
	if q := r.Holdings["U2000002"][2].Positions["DE0007164600"].Quantity; !q.Equal(d("6")) {
		t.Errorf("B SAP on 03-04 = %s", q)
	}
	st := r.Stats
	if st.Statements != 8 || st.Trades.Read != 2 || len(st.Accounts) != 2 {
		t.Fatalf("stats = %+v", st)
	}
	sa, sb := st.Accounts["U1000001"], st.Accounts["U2000002"]
	if sa.Statements != 4 || sa.Trades.Read != 1 || sa.Positions != 7 || !sa.From.Equal(day("2026-03-02")) ||
		!sa.To.Equal(day("2026-03-05")) || sa.Prices != 7 {
		t.Errorf("account A stats = %+v", sa)
	}
	if sb.Statements != 4 || sb.Trades.Read != 1 || sb.Positions != 3 || sb.Prices != 3 {
		t.Errorf("account B stats = %+v", sb)
	}
	// SAP is marked by both accounts on 03-04 and 03-05: one price per ISIN and day.
	if st.Prices != 8 {
		t.Errorf("distinct prices = %d, want 8", st.Prices)
	}
}
