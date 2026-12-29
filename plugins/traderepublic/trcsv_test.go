package traderepublic

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// TestPlugin builds the plugin (always on, nothing to configure): it contributes the file reader
// of Trade Republic and registers the broker's keys; it dials nothing.
func TestPlugin(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	cs := host.Contributions[invest.BrokerSource](b.Graph)
	if len(cs) != 1 || cs[0].Value.Broker != invest.BrokerTradeRepublic || cs[0].Value.Statement == nil || cs[0].Value.Feed != nil {
		t.Fatalf("contributions = %+v", cs)
	}
	if _, err := cs[0].Value.Statement(readFixture(t, "tr_export.csv")); err != nil {
		t.Fatal(err)
	}
	if v := b.Module.(*Module).Vocabulary(); len(v) != 3 || v[0].Key != "trade_republic" || v[1].Key != "tr_csv" {
		t.Fatalf("vocabulary %+v", v)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestParse(t *testing.T) {
	b, err := Parse(readFixture(t, "tr_export.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if b.Broker != invest.BrokerTradeRepublic || b.Skipped != 2 { // card payment, crypto
		t.Errorf("batch = %+v skipped=%d", b.Broker, b.Skipped)
	}
	want := []struct {
		kind invest.EventKind
		isin string
		qty  string
		eur  string
		fee  string
		tax  string
		id   string
	}{
		{invest.KindBuy, "US0378331005", "40", "-4000", "1", "0", "tx-0001"},
		{invest.KindBuy, "IE00BK5BQT80", "4.5", "-500", "0", "0", "tx-0002"},
		{invest.KindDividend, "IE00BK5BQT80", "0", "12.4", "0", "-2.27", "tx-0004"},
		{invest.KindSell, "US0378331005", "20", "1800", "1", "0", "tx-0005"},
	}
	if len(b.Events) != len(want) {
		t.Fatalf("events = %+v", b.Events)
	}
	for i, w := range want {
		e := b.Events[i]
		if e.Kind != w.kind || e.ISIN != w.isin || !e.Quantity.Equal(d(w.qty)) || !e.AmountEUR.Equal(d(w.eur)) ||
			!e.FeeEUR.Equal(d(w.fee)) || !e.TaxEUR.Equal(d(w.tax)) || e.SourceID != w.id {
			t.Errorf("event %d = %s %s q=%s eur=%s fee=%s tax=%s id=%s", i, e.Kind, e.ISIN, e.Quantity, e.AmountEUR, e.FeeEUR, e.TaxEUR, e.SourceID)
		}
	}
	if b.Instruments["US0378331005"].Kind != invest.InstrumentStock || b.Instruments["IE00BK5BQT80"].Kind != invest.InstrumentETF {
		t.Errorf("instruments = %+v", b.Instruments)
	}
}

func TestParseTRCSVVariants(t *testing.T) {
	// German headers, semicolons, decimal commas, no id column: ids come from row content.
	csv := "Datum;Typ;ISIN;Name;Anzahl;Betrag;Gebühr;Steuern;Währung\n" +
		"10.01.2026;Kauf;US0378331005;Apple;2;-1.234,50;1,00;;EUR\n" +
		"10.01.2026;Kauf;US0378331005;Apple;2;-1.234,50;1,00;;EUR\n" +
		"11.01.2026;Zinsen;;;;3,21;;-0,85;EUR\n" +
		"12.01.2026;Kauf;US0378331005;Apple;2;-100;;;USD\n"
	b, err := Parse([]byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Events) != 3 || b.Skipped != 1 {
		t.Fatalf("events=%d skipped=%d", len(b.Events), b.Skipped)
	}
	if !b.Events[0].AmountEUR.Equal(d("-1234.5")) || b.Events[0].SourceID == b.Events[1].SourceID ||
		!strings.HasPrefix(b.Events[0].SourceID, "row:") {
		t.Errorf("events = %+v / %+v", b.Events[0], b.Events[1])
	}
	again, _ := Parse([]byte(csv))
	if again.Events[1].SourceID != b.Events[1].SourceID {
		t.Error("row ids are not stable across parses")
	}
	if e := b.Events[2]; e.Kind != invest.KindInterest || !e.TaxEUR.Equal(d("-0.85")) {
		t.Errorf("interest = %+v", e)
	}
	for _, bad := range []string{"", "a,b\n1,2\n", "\xff\xfe"} {
		if _, err := Parse([]byte(bad)); !errors.Is(err, invest.ErrBadFile) {
			t.Errorf("Parse(%q) = %v", bad, err)
		}
	}
}

func TestParseTRCSVNewestFirstSameDay(t *testing.T) {
	// Newest first and dates only: the same-day sell is listed above its buy.
	csv := "Datum;Typ;ISIN;Name;Anzahl;Betrag;Gebühr;Steuern;Währung\n" +
		"12.01.2026;Verkauf;US0378331005;Apple;2;250,00;1,00;;EUR\n" +
		"12.01.2026;Kauf;US0378331005;Apple;2;-200,00;1,00;;EUR\n" +
		"10.01.2026;Kauf;IE00BK5BQT80;FTSE All-World;1;-100,00;;;EUR\n"
	b, err := Parse([]byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	var kinds []invest.EventKind
	for _, e := range b.Events {
		kinds = append(kinds, e.Kind)
	}
	if !slices.Equal(kinds, []invest.EventKind{invest.KindBuy, invest.KindBuy, invest.KindSell}) || b.Events[0].ISIN != "IE00BK5BQT80" {
		t.Fatalf("order = %v, want the buy before the same-day sell", kinds)
	}
}

// TestCoreStandIn: invest's tests read the Trade Republic export as a batch in JSON
// (internal/invest/testdata/tr_export.batch.json, the core's tests import no plugin); that file must
// stay what Parse reads from testdata/tr_export.csv, or invest's tests drift away from the reader.
func TestCoreStandIn(t *testing.T) {
	b, err := Parse(readFixture(t, "tr_export.csv"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../internal/invest/testdata/tr_export.batch.json")
	if err != nil {
		t.Fatal(err)
	}
	var stand invest.Batch
	if err := json.Unmarshal(raw, &stand); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(stand)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("internal/invest/testdata/tr_export.batch.json is not what Parse reads from tr_export.csv:\n got %s\nwant %s", got, want)
	}
}
