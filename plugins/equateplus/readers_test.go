package equateplus

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fx "github.com/siriusfreak/lifeholder/sdk/ports/fx"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// eqpISIN is a synthetic ISIN with a valid check digit.
const eqpISIN = "US00000EQP03"

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func eqDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(d(want)) {
		t.Errorf("%s = %s, want %s", what, got.String(), want)
	}
}

func eqpDay(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// eqpRates: 1 EUR = 1.10 USD in March, 1.20 USD in June (synthetic).
func eqpRates() fx.Table {
	return fx.NewTable(map[string][]fx.Quote{"USD": {
		{Day: eqpDay("2026-03-16"), PerEUR: d("1.10")},
		{Day: eqpDay("2026-06-15"), PerEUR: d("1.20")},
		{Day: eqpDay("2026-09-01"), PerEUR: d("1.25")},
	}})
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestReadHistory(t *testing.T) {
	if !invest.ValidISIN(eqpISIN) {
		t.Fatal("test ISIN invalid")
	}
	data := readFixture(t, "history.csv")
	if _, err := ReadHistory(data, invest.EquatePlusOptions{}); !errors.Is(err, invest.ErrInvalid) {
		t.Fatalf("no ISIN anywhere: %v", err)
	}
	f, err := ReadHistory(data, invest.EquatePlusOptions{ISIN: eqpISIN})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Rows) != 4 || f.Skipped != 1 {
		t.Fatalf("rows %d skipped %d: %+v", len(f.Rows), f.Skipped, f.Rows)
	}
	kinds := []invest.PlanRowKind{invest.PlanVest, invest.PlanSellToCover, invest.PlanVest, invest.PlanTransferOut}
	for i, k := range kinds {
		if f.Rows[i].Kind != k {
			t.Errorf("row %d kind %s, want %s", i, f.Rows[i].Kind, k)
		}
	}
	if f.Rows[0].SourceID != "vest:REL-0001" || f.Rows[1].SourceID != "sell_to_cover:STC-0001" {
		t.Errorf("source ids %q %q", f.Rows[0].SourceID, f.Rows[1].SourceID)
	}
	b, noRate := invest.EquatePlusBatch(f, eqpRates())
	if noRate != 0 || len(b.Events) != 4 || b.Broker != invest.BrokerEquatePlus {
		t.Fatalf("batch %+v (no rate %d)", b, noRate)
	}
	vest, stc := b.Events[0], b.Events[1]
	if vest.Kind != invest.KindTransferIn || vest.Currency != "USD" || !strings.HasPrefix(vest.SourceID, invest.VestSourcePrefix) {
		t.Errorf("vest %+v", vest)
	}
	eqDec(t, "vest qty", vest.Quantity, "100")
	eqDec(t, "vest USD", vest.Amount, "11000")
	eqDec(t, "vest EUR", vest.AmountEUR, "10000") // 11 000 USD / 1.10
	eqDec(t, "fx", vest.FXRate, "0.9090909091")
	if stc.Kind != invest.KindSell || !strings.HasPrefix(stc.SourceID, invest.SellToCoverSourcePrefix) {
		t.Errorf("sell to cover %+v", stc)
	}
	eqDec(t, "stc EUR", stc.AmountEUR, "4500")
	eqDec(t, "stc fee EUR", stc.FeeEUR, "10")
	eqDec(t, "june vest EUR", b.Events[2].AmountEUR, "5000") // 6 000 USD / 1.20
	if b.Events[3].Kind != invest.KindTransferOut || !b.Events[3].Quantity.Equal(d("55")) {
		t.Errorf("transfer %+v", b.Events[3])
	}
	if b.Instruments[eqpISIN].Name != "EXAMPLE WIDGETS INC" || b.Instruments[eqpISIN].Kind != invest.InstrumentStock {
		t.Errorf("instrument %+v", b.Instruments)
	}
	// A day without a rate is not guessed.
	_, noRate = invest.EquatePlusBatch(f, fx.Table{})
	if noRate != 4 {
		t.Errorf("no rates: %d", noRate)
	}
}

// The release-confirmation layout: one row per vest with the shares sold to cover; semicolons,
// German decimals, no reference → content hash ids that repeat on re-parse.
func TestParseEquatePlusReleaseLayout(t *testing.T) {
	data := []byte("Release date;Shares released;FMV per share;Currency;Shares sold to cover;Sale price;ISIN\n" +
		"16.03.2026;100;110,00;EUR;45;109,50;" + eqpISIN + "\n" +
		"16/06/2026;10;120,00;EUR;;;" + eqpISIN + "\n")
	f, err := ReadHistory(data, invest.EquatePlusOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Rows) != 3 || f.Rows[0].Kind != invest.PlanVest || f.Rows[1].Kind != invest.PlanSellToCover || f.Rows[2].Kind != invest.PlanVest {
		t.Fatalf("rows %+v", f.Rows)
	}
	eqDec(t, "sold", f.Rows[1].Quantity, "45")
	eqDec(t, "proceeds", f.Rows[1].Amount, "4927.5")
	if !f.Rows[2].Date.Equal(eqpDay("2026-06-16")) {
		t.Errorf("dd/mm date %v", f.Rows[2].Date)
	}
	again, _ := ReadHistory(data, invest.EquatePlusOptions{})
	for i := range f.Rows {
		if f.Rows[i].SourceID != again.Rows[i].SourceID || f.Rows[i].SourceID == "" {
			t.Errorf("row %d id %q vs %q", i, f.Rows[i].SourceID, again.Rows[i].SourceID)
		}
	}
	b, _ := invest.EquatePlusBatch(f, fx.Table{})
	if len(b.Events) != 3 || !b.Events[0].FXRate.Equal(decimal.NewFromInt(1)) {
		t.Errorf("EUR batch %+v", b.Events)
	}
}

func TestParseEQPDate(t *testing.T) {
	for in, want := range map[string]string{"2026-03-16": "2026-03-16", "16.03.2026": "2026-03-16", "16 Mar 2026": "2026-03-16",
		"16-Mar-2026": "2026-03-16", "Mar 16, 2026": "2026-03-16", "16/03/2026": "2026-03-16", "3 Okt 2026": "2026-10-03",
		"03/16/2026": "2026-03-16"} {
		got, ok := parseEQPDate(in)
		if !ok || got.Format(time.DateOnly) != want {
			t.Errorf("%q = %v %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "31/02/2026", "13 Foo 2026"} {
		if _, ok := parseEQPDate(bad); ok {
			t.Errorf("%q parsed", bad)
		}
	}
	for in, want := range map[string]invest.PlanRowKind{"Release": invest.PlanVest, "Vesting": invest.PlanVest, "Sell to Cover": invest.PlanSellToCover,
		"Sale for tax": invest.PlanSellToCover, "Sell": invest.PlanSell, "Verkauf": invest.PlanSell, "ESPP Purchase": invest.PlanPurchase, "Dividend": invest.PlanDividend,
		"Transfer to broker": invest.PlanTransferOut, "Award release": invest.PlanVest, "Shares vested": invest.PlanVest,
		"Dividend reinvestment": invest.PlanDividend} {
		if k, ok := eqpTypeKind(in); !ok || k != want {
			t.Errorf("%q = %s %v", in, k, ok)
		}
	}
	for _, skip := range []string{"Allocation", "Grant", "Lapse", "Release cancelled", "Forfeiture", "", "Award", "Transfer in"} {
		if _, ok := eqpTypeKind(skip); ok {
			t.Errorf("%q kept", skip)
		}
	}
}

func TestReadExtraction(t *testing.T) {
	doc := uuid.New()
	raw := []byte(`{"document_kind":"release_confirmation","isin":null,"security":"EXAMPLE WIDGETS INC","currency":"USD",
		"vests":[{"date":"2026-03-16","shares":"100","price":"110.00","shares_sold":"45","sale_price":null,"plan":"RSU","reference":"R-1"}],
		"sales":[{"date":"2026-04-01","shares":"5","price":"120","fees":"1.5","sell_to_cover":false,"reference":null}]}`)
	if _, err := ReadExtraction(raw, doc, ""); !errors.Is(err, invest.ErrBadFile) {
		t.Fatalf("no ISIN: %v", err)
	}
	f, err := ReadExtraction(raw, doc, eqpISIN)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Rows) != 3 || f.Rows[0].Kind != invest.PlanVest || f.Rows[1].Kind != invest.PlanSellToCover || f.Rows[2].Kind != invest.PlanSell {
		t.Fatalf("rows %+v", f.Rows)
	}
	if f.Rows[0].SourceID != "vest:pdf:"+doc.String()+":v0" || f.Rows[0].Kind != invest.PlanVest {
		t.Errorf("id %q", f.Rows[0].SourceID)
	}
	eqDec(t, "stc at vest price", f.Rows[1].Amount, "4950")
}

// Slash dates: the rows decide when a part is above 12; else the caller's order, else the export's
// locale (a format in the header, German columns, semicolons); an ambiguous file is rejected.
func TestEquatePlusSlashDates(t *testing.T) {
	file := func(header, d1, d2 string) []byte {
		return []byte(header + "\n" + d1 + ",Release,100,110.00,USD," + eqpISIN + ",R-1\n" +
			d2 + ",Release,10,120.00,USD," + eqpISIN + ",R-2\n")
	}
	en := "Date,Transaction type,Quantity,Price,Currency,ISIN,Reference"
	dates := func(f invest.EquatePlusFile) string {
		var out []string
		for _, r := range f.Rows {
			out = append(out, r.Date.Format(time.DateOnly))
		}
		return strings.Join(out, " ")
	}
	// 13/04 settles day first for the whole file: 03/05 is 3 May.
	f, err := ReadHistory(file(en, "13/04/2026", "03/05/2026"), invest.EquatePlusOptions{})
	if err != nil || dates(f) != "2026-04-13 2026-05-03" {
		t.Fatalf("day first: %v %v", dates(f), err)
	}
	// 04/13 settles month first: 05/03 is 3 May as well.
	f, err = ReadHistory(file(en, "04/13/2026", "05/03/2026"), invest.EquatePlusOptions{})
	if err != nil || dates(f) != "2026-04-13 2026-05-03" {
		t.Fatalf("month first: %v %v", dates(f), err)
	}
	// Both in one file: broken.
	if _, err := ReadHistory(file(en, "13/04/2026", "04/13/2026"), invest.EquatePlusOptions{}); !errors.Is(err, invest.ErrBadFile) {
		t.Errorf("mixed: %v", err)
	}
	// Only ambiguous dates and an English header: rejected, not guessed.
	_, err = ReadHistory(file(en, "03/04/2026", "05/06/2026"), invest.EquatePlusOptions{})
	if !errors.Is(err, invest.ErrInvalid) || !strings.Contains(err.Error(), "03/04/2026") {
		t.Errorf("ambiguous: %v", err)
	}
	// The caller's order decides; one the rows contradict is refused.
	f, err = ReadHistory(file(en, "03/04/2026", "05/06/2026"), invest.EquatePlusOptions{DateOrder: invest.DateMDY})
	if err != nil || dates(f) != "2026-03-04 2026-05-06" {
		t.Errorf("mdy choice: %v %v", dates(f), err)
	}
	if _, err := ReadHistory(file(en, "13/04/2026", "03/05/2026"), invest.EquatePlusOptions{DateOrder: invest.DateMDY}); !errors.Is(err, invest.ErrInvalid) {
		t.Errorf("choice against the rows: %v", err)
	}
	if _, err := ReadHistory(file(en, "03/04/2026", "05/06/2026"), invest.EquatePlusOptions{DateOrder: "ymd"}); !errors.Is(err, invest.ErrInvalid) {
		t.Errorf("bad order: %v", err)
	}
	// The export's locale: a format in the date column's name, German column names, semicolons.
	f, err = ReadHistory(file(strings.Replace(en, "Date", "Date (MM/DD/YYYY)", 1), "03/04/2026", "05/06/2026"), invest.EquatePlusOptions{})
	if err != nil || dates(f) != "2026-03-04 2026-05-06" {
		t.Errorf("format in the header: %v %v", dates(f), err)
	}
	de := "Datum,Transaktionsart,Anzahl,Kurs,Währung,ISIN,Referenz"
	f, err = ReadHistory(file(de, "03/04/2026", "05/06/2026"), invest.EquatePlusOptions{})
	if err != nil || dates(f) != "2026-04-03 2026-06-05" {
		t.Errorf("German header: %v %v", dates(f), err)
	}
	semi := []byte(strings.ReplaceAll(string(file(en, "03/04/2026", "05/06/2026")), ",", ";"))
	f, err = ReadHistory(semi, invest.EquatePlusOptions{})
	if err != nil || dates(f) != "2026-04-03 2026-06-05" {
		t.Errorf("semicolons: %v %v", dates(f), err)
	}
	// Equal day and month, or no slash dates: nothing to decide.
	if _, err := ReadHistory(file(en, "04/04/2026", "16 Mar 2026"), invest.EquatePlusOptions{}); err != nil {
		t.Errorf("unambiguous: %v", err)
	}
}

// A format spelled in the date column's name decides (headerDateOrder).
func TestHeaderDateOrder(t *testing.T) {
	for h, want := range map[string]string{"Date (MM/DD/YYYY)": invest.DateMDY, "Date (DD/MM/YYYY)": invest.DateDMY, "Date": ""} {
		if got := headerDateOrder([]string{h, "Quantity"}, 0, ','); got != want {
			t.Errorf("%q = %q, want %q", h, got, want)
		}
	}
}

// Net settlement rows: the plan withheld shares for the tax instead of selling them.
func TestEquatePlusWithholding(t *testing.T) {
	for _, in := range []string{"Shares withheld for tax", "Net settlement", "Release - shares withheld", "Aktieneinbehalt"} {
		if k, ok := eqpTypeKind(in); !ok || k != invest.PlanWithhold {
			t.Errorf("%q = %s %v", in, k, ok)
		}
	}
	if k, _ := eqpTypeKind("Dividend withholding tax"); k == invest.PlanWithhold {
		t.Error("dividend withholding tax read as share withholding")
	}
	data := []byte("Release date;Shares released;FMV per share;Currency;Shares withheld;ISIN;Reference\n" +
		"16.03.2026;100;110,00;EUR;45;" + eqpISIN + ";R-9\n")
	f, err := ReadHistory(data, invest.EquatePlusOptions{})
	if err != nil || len(f.Rows) != 2 || f.Rows[1].Kind != invest.PlanWithhold || !f.Rows[1].Quantity.Equal(d("45")) {
		t.Fatalf("rows %+v %v", f.Rows, err)
	}
	b, _ := invest.EquatePlusBatch(f, fx.Table{})
	w := b.Events[1]
	if w.Kind != invest.KindTransferOut || !w.Amount.IsZero() || w.SourceID != invest.WithholdSourcePrefix+"R-9" {
		t.Errorf("withholding event %+v", w)
	}
}

// An invented allocations download of a transfer: 125 shares of two grants.
const allocTransfer = "\ufeff\"Plan\",\"Instrument\",\"Quantity\"\n" +
	"\"Share Plan Account\",\"Example Widgets Inc. Common Shares\",\"75\"\n" +
	"\"Share Plan Account\",\"Example Widgets Inc. Common Shares\",\"50\"\n"

// allocVest builds a vest download of shares (one grant per entry) at price with tax.
func allocVest(price string, tax string, shares ...string) []byte {
	var b strings.Builder
	b.WriteString("\"Plan\",\"Instrument\",\"Cost basis\",\"Cost basis (unit)\",\"Gain per unit\",\"Gain per unit (unit)\",\"Quantity\",\"Tax amount (withheld)\"\n")
	for i, s := range shares {
		t := "US$ 0.00"
		if i == 0 {
			t = tax
		}
		b.WriteString("\"Restricted Stock\",\"Restricted Stock\",0.00,\"US$\"," + price + ",\"US$\",\"" + s + "\",\"" + t + "\"\n")
	}
	return []byte(b.String())
}

func TestReadAllocations(t *testing.T) {
	a, err := parseAllocations(allocVest("66.0000", "US$ 6,600.00", "150", "1,125", "15"))
	if err != nil {
		t.Fatal(err)
	}
	if a.Layout != invest.AllocVest || a.Grants != 3 || a.Currency != "USD" || a.Plan != "Restricted Stock" || a.Key == "" {
		t.Fatalf("vest %+v", a)
	}
	eqDec(t, "shares", a.Shares, "1290")
	eqDec(t, "price", a.Price, "66")
	eqDec(t, "tax", a.Tax, "6600")
	eqDec(t, "value", a.Value(), "85140")
	if !IsAllocations(allocVest("55", "US$ 1.00", "1")) || !IsAllocations([]byte(allocTransfer)) ||
		IsAllocations([]byte("Date,Transaction type,Quantity\n")) {
		t.Error("layout detection")
	}
	// The same download is the same key; another is not.
	b, _ := parseAllocations(allocVest("66.0000", "US$ 6,600.00", "150", "1,125", "15"))
	c, _ := parseAllocations(allocVest("66.0000", "US$ 6,600.00", "150", "1,125", "16"))
	if a.Key != b.Key || a.Key == c.Key {
		t.Errorf("keys %s %s %s", a.Key, b.Key, c.Key)
	}
	tr, err := parseAllocations([]byte(allocTransfer))
	if err != nil || tr.Layout != invest.AllocTransfer || !tr.Shares.Equal(d("125")) || tr.Grants != 2 ||
		!strings.Contains(tr.Instrument, "Example Widgets") {
		t.Fatalf("transfer %+v %v", tr, err)
	}
	// A comma always groups thousands in these exports: «1,450» is 1 450 shares, not 1.45.
	big, err := parseAllocations([]byte("\"Plan\",\"Instrument\",\"Quantity\"\n\"Share Plan Account\",\"X Shares\",\"1,450\"\n"))
	if err != nil || !big.Shares.Equal(d("1450")) {
		t.Errorf("thousands %+v %v", big, err)
	}
	for name, data := range map[string]string{
		"negative":     string(allocVest("55", "US$ 1.00", "-5")),
		"two prices":   strings.Replace(string(allocVest("55", "US$ 1.00", "5", "6")), "55,\"US$\",\"6\"", "56,\"US$\",\"6\"", 1),
		"no currency":  strings.ReplaceAll(string(allocVest("55", "1.00", "5")), "\"US$\"", "\"\""),
		"no rows":      "\"Plan\",\"Instrument\",\"Quantity\"\n",
		"bad quantity": "\"Plan\",\"Instrument\",\"Quantity\"\n\"P\",\"I\",\"1,23\"\n",
	} {
		if _, err := parseAllocations([]byte(data)); !errors.Is(err, invest.ErrBadFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// confirmationText is an invented «Confirmation of transfer» text layer as the PDF reader returns
// it: labels and values on separate lines, a thin space grouping the quantity.
func confirmationText(units, account string) []string {
	return []string{"Page 1 / 1\nA. Person\nExample Widgets GmbH Somestreet 1\n10000 BERLIN\n" +
		"Example Plan Services Limited\nUser ID: 00000000\nConfirmation of transfer\n" +
		"CUSIP: \nX00000000\nISIN: \n" + eqpISIN + "\nInstrument: \nEXCL\nTransaction ID: \nTEST000000000001\n" +
		"Execution date: \n14 Apr 2026 \nSettlement date: \n28 Apr 2026\nExample Widgets Inc. Common Shares\n" +
		"Transfer\n" + units + " units\nTransfer quantity\n" +
		"Net units will be credited to your brokerage account " + account + " at EXAMPLE BROKER LTD\n  \n"}
}

func TestReadConfirmation(t *testing.T) {
	tr, ok, err := ReadConfirmation(confirmationText("1 450", "U1234567"))
	if !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if tr.ISIN != eqpISIN || tr.TransactionID != "TEST000000000001" || tr.Ticker != "EXCL" ||
		!tr.Executed.Equal(eqpDay("2026-04-14")) || tr.Settled == nil || !tr.Settled.Equal(eqpDay("2026-04-28")) ||
		!tr.Shares.Equal(d("1450")) || tr.DestinationAccount != "U1234567" || tr.DestinationBroker != "EXAMPLE BROKER LTD" ||
		tr.Name != "Example Widgets Inc. Common Shares" {
		t.Fatalf("transfer %+v", tr)
	}
	if _, ok, _ := ReadConfirmation([]string{"Wertpapierabrechnung Kauf\nISIN: DE0001102580"}); ok {
		t.Error("another document read as a confirmation")
	}
	if _, ok, _ := ReadConfirmation(nil); ok {
		t.Error("no text read as a confirmation")
	}
	bad := confirmationText("125", "U1234567")
	bad[0] = strings.Replace(bad[0], eqpISIN, "US0000000000", 1)
	if _, ok, err := ReadConfirmation(bad); !ok || !errors.Is(err, invest.ErrBadFile) {
		t.Errorf("bad ISIN: %v %v", ok, err)
	}
}

// xc is one cell of an invented sheet: its reference, its value, a number or a string (shared, or
// inline when inline is set).
type xc struct {
	ref, v      string
	num, inline bool
}

func xs(ref, v string) xc { return xc{ref: ref, v: v} }
func xn(ref, v string) xc { return xc{ref: ref, v: v, num: true} }
func xi(ref, v string) xc { return xc{ref: ref, v: v, inline: true} }
func xlsxSerial(day string, frac string) string {
	return fmt.Sprintf("%d.%s", int(eqpDay(day).Sub(time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)).Hours()/24), frac)
}

// buildXLSX writes a minimal workbook of one sheet with the cells of rows (row number = index + 1;
// empty rows are left out like the plan's export leaves out empty cells).
func buildXLSX(t *testing.T, rows [][]xc) []byte {
	t.Helper()
	var shared []string
	idx := map[string]int{}
	var sheet strings.Builder
	sheet.WriteString(`<?xml version="1.0" encoding="UTF-8"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xmlEscape(&b, s)
		return b.String()
	}
	for i, r := range rows {
		if len(r) == 0 {
			continue
		}
		fmt.Fprintf(&sheet, `<row r="%d">`, i+1)
		for _, c := range r {
			switch {
			case c.num:
				fmt.Fprintf(&sheet, `<c r="%s" t="n"><v>%s</v></c>`, c.ref, c.v)
			case c.inline:
				fmt.Fprintf(&sheet, `<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, c.ref, esc(c.v))
			default:
				n, ok := idx[c.v]
				if !ok {
					n = len(shared)
					idx[c.v] = n
					shared = append(shared, c.v)
				}
				fmt.Fprintf(&sheet, `<c r="%s" t="s"><v>%d</v></c>`, c.ref, n)
			}
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)
	var sst strings.Builder
	fmt.Fprintf(&sst, `<?xml version="1.0" encoding="UTF-8"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="%d" uniqueCount="%d">`,
		len(shared), len(shared))
	for _, s := range shared {
		fmt.Fprintf(&sst, `<si><t>%s</t></si>`, esc(s))
	}
	sst.WriteString(`</sst>`)
	files := []struct{ name, body string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
			`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
			`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>` +
			`</Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` +
			`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><workbookPr date1904="false"/>` +
			`<sheets><sheet name="Completed transactions" sheetId="1" r:id="rId3"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Target="sharedStrings.xml" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings"/>` +
			`<Relationship Id="rId3" Target="worksheets/sheet1.xml" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet"/></Relationships>`},
		{"xl/sharedStrings.xml", sst.String()},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range files {
		w, err := zw.Create(f.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const eqpInstrument = "Example Widgets Inc. Common Shares"

// completedTransactions is an invented «Completed transactions» export of the owner's year, newest
// first as the plan lists it: the August vest delivered (tax from the payroll), the May vest sold
// to cover, the April transfer to the broker (an earlier attempt cancelled), the February vest sold
// to cover. Empty cells are absent.
func completedTransactions(t *testing.T) []byte {
	header := []string{"Order reference", "Date", "Order type", "Quantity", "Status", "Execution price", "Instrument",
		"Product type", "Strike price / cost basis", "Taxes withheld", "Fees", "Net proceeds", "Net units",
		"Foreign exchange currency", "Foreign exchange rate", "Net proceeds after foreign exchange"}
	var h []xc
	for i, name := range header {
		h = append(h, xs(fmt.Sprintf("%c5", 'A'+i), name))
	}
	return buildXLSX(t, [][]xc{
		{xs("A1", "Participant name"), xs("B1", "A. Person")},
		{xs("A2", "User ID"), xs("B2", "00000000")},
		{xs("A3", "As of date"), xs("B3", "20 Nov 2026, 10:00:00 CET")},
		nil,
		h,
		{xs("A6", "TEST0005"), xn("B6", xlsxSerial("2026-09-02", "71")), xs("C6", "Delivery"), xn("D6", "150.0"), xs("E6", "Executed"),
			xn("F6", "120.0"), xs("G6", eqpInstrument), xs("H6", "restricted stock units"), xn("J6", "7200.0"), xn("K6", "0.0"),
			xn("M6", "150.0")},
		{xs("A7", "TEST0004"), xn("B7", xlsxSerial("2026-06-02", "72")), xs("C7", "Sell-to-cover"), xn("D7", "180.0"), xs("E7", "Executed"),
			xn("F7", "120.0"), xs("G7", eqpInstrument), xs("H7", "restricted stock units"), xn("J7", "9550.0"), xn("K7", "10.0"),
			xn("L7", "40.0"), xn("M7", "100.0"), xs("N7", "€"), xn("O7", "0.83"), xn("P7", "33.2")},
		{xs("A8", "TEST0003"), xn("B8", xlsxSerial("2026-04-14", "5")), xs("C8", "Transfer"), xn("D8", "125.0"), xs("E8", "Executed"),
			xs("G8", eqpInstrument), xi("H8", "shares"), xn("J8", "0.0"), xn("K8", "0.0"), xn("M8", "125.0")},
		{xs("A9", "TEST0002"), xn("B9", xlsxSerial("2026-03-20", "8")), xs("C9", "Transfer"), xn("D9", "125.0"), xs("E9", "Cancelled"),
			xs("G9", eqpInstrument), xi("H9", "shares"), xn("M9", "125.0")},
		{xs("A10", "TEST0001"), xn("B10", xlsxSerial("2026-02-25", "8")), xs("C10", "Sell-to-cover"), xn("D10", "225.0"),
			xs("E10", "Executed"), xn("F10", "66.0"), xs("G10", eqpInstrument), xs("H10", "restricted stock units"), xn("J10", "6550.0"),
			xn("K10", "10.0"), xn("L10", "40.0"), xn("M10", "125.0"), xs("N10", "€"), xn("O10", "0.9"), xn("P10", "36.0")},
	})
}

func TestReadOrders(t *testing.T) {
	data := completedTransactions(t)
	if !IsWorkbook(data) || IsWorkbook([]byte(allocTransfer)) {
		t.Fatal("xlsx detection")
	}
	os, err := ReadOrders(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(os) != 5 {
		t.Fatalf("orders %+v", os)
	}
	// Oldest first; days from the serials, the time of day dropped.
	first := os[0]
	if first.Reference != "TEST0001" || first.Kind != invest.OrderSellToCover || !first.Date.Equal(eqpDay("2026-02-25")) || !first.Done() ||
		first.Instrument != eqpInstrument || first.FXCurrency != "€" {
		t.Fatalf("first %+v", first)
	}
	eqDec(t, "gross", first.Quantity, "225")
	eqDec(t, "sold", first.Sold(), "100")
	eqDec(t, "price", first.Price, "66")
	eqDec(t, "tax", first.Tax, "6550")
	eqDec(t, "fees", first.Fees, "10")
	eqDec(t, "net", first.NetProceeds, "40")
	eqDec(t, "fx", first.FXRate, "0.9")
	cancelled := os[1]
	if cancelled.Kind != invest.OrderTransfer || cancelled.Done() || cancelled.Product != "shares" || !cancelled.Price.IsZero() {
		t.Errorf("cancelled %+v", cancelled)
	}
	if os[2].Kind != invest.OrderTransfer || !os[2].Done() || !os[2].Date.Equal(eqpDay("2026-04-14")) {
		t.Errorf("transfer %+v", os[2])
	}
	if s := os[3]; s.Kind != invest.OrderSellToCover || !s.Sold().Equal(d("80")) || !s.Date.Equal(eqpDay("2026-06-02")) {
		t.Errorf("may %+v", s)
	}
	if d := os[4]; d.Kind != invest.OrderDelivery || !d.Sold().IsZero() || !d.Date.Equal(eqpDay("2026-09-02")) {
		t.Errorf("delivery %+v", d)
	}
	for typ, kind := range map[string]string{"Sell-to-cover": invest.OrderSellToCover, "Delivery": invest.OrderDelivery, "Transfer": invest.OrderTransfer,
		"Sell at market price": invest.OrderSell, "Purchase": invest.OrderPurchase, "Dividend reinvestment": ""} {
		if got := orderKind(typ); got != kind {
			t.Errorf("%s: %q", typ, got)
		}
	}
	if _, err := ReadOrders(buildXLSX(t, [][]xc{{xs("A1", "Something else")}})); !errors.Is(err, invest.ErrBadFile) {
		t.Errorf("other sheet: %v", err)
	}
	if _, err := ReadOrders([]byte("PK\x03\x04garbage")); !errors.Is(err, invest.ErrBadFile) {
		t.Errorf("garbage: %v", err)
	}
}

// xmlEscape is encoding/xml's EscapeText (kept here so the helper reads on its own).
func xmlEscape(b *bytes.Buffer, s string) error {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	_, err := b.WriteString(r.Replace(s))
	return err
}

func TestExcelDay(t *testing.T) {
	for _, c := range []struct {
		in    string
		d1904 bool
		want  string
		ok    bool
	}{
		{"46000.99999", false, "2025-12-09", true}, // the time of day never moves the day
		{"46000", false, "2025-12-09", true},
		{"61", false, "1900-03-01", true},
		{"60", false, "", false}, // Excel's 29 February 1900
		{"44538", true, "2025-12-09", true},
		{"2 Jan 2027", false, "2027-01-02", true},
		{"-3", false, "", false},
	} {
		got, ok := excelDay(c.in, c.d1904)
		if ok != c.ok || (ok && got.Format(time.DateOnly) != c.want) {
			t.Errorf("%s: %v %v", c.in, got, ok)
		}
	}
}

// An invented «Upcoming asset availability» download: quarterly vests, one already past (the test
// clock is 20 Nov 2026).
const upcomingCSV = "\ufeff\"Plan\",\"Available from\",\"Instrument type\",\"Quantity\",\"Current value\",\"Current value (unit)\"\n" +
	"\"Restricted Stock\",\"15 Aug 2026\",\"restricted stock unit\",\"60\",5400.00,\"€\"\n" +
	"\"Restricted Stock\",\"30 Nov 2026\",\"restricted stock unit\",\"60\",5400.00,\"€\"\n" +
	"\"Restricted Stock\",\"15 Feb 2027\",\"restricted stock unit\",\"1,050\",94500.00,\"€\"\n" +
	"\"Restricted Stock\",\"15 May 2027\",\"restricted stock unit\",\"35\",3150.00,\"€\"\n"

func TestReadSchedule(t *testing.T) {
	if !IsSchedule([]byte(upcomingCSV)) || IsSchedule([]byte(allocTransfer)) {
		t.Fatal("detection")
	}
	vs, err := ReadSchedule([]byte(upcomingCSV))
	if err != nil || len(vs) != 4 {
		t.Fatalf("%+v %v", vs, err)
	}
	if !vs[0].Date.Equal(eqpDay("2026-08-15")) || !vs[3].Date.Equal(eqpDay("2027-05-15")) || vs[1].Plan != "Restricted Stock" ||
		vs[1].InstrumentType != "restricted stock unit" || vs[1].FileCurrency != "EUR" || !vs[1].FileValue.Equal(d("5400")) {
		t.Errorf("rows %+v", vs)
	}
	eqDec(t, "thousands", vs[2].Shares, "1050")
	// The plan spells September «Sept» in these files.
	if sep, err := ReadSchedule([]byte(strings.Replace(upcomingCSV, "15 May 2027", "15 Sept 2027", 1))); err != nil ||
		!sep[3].Date.Equal(eqpDay("2027-09-15")) {
		t.Errorf("Sept: %+v %v", sep, err)
	}
	for name, data := range map[string]string{
		"bad date":  strings.Replace(upcomingCSV, "30 Nov 2026", "someday", 1),
		"bad qty":   strings.Replace(upcomingCSV, "\"35\"", "\"-4\"", 1),
		"no rows":   "\"Plan\",\"Available from\",\"Quantity\"\n",
		"other csv": allocTransfer,
	} {
		if _, err := ReadSchedule([]byte(data)); !errors.Is(err, invest.ErrBadFile) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
