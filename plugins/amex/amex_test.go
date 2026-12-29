package amex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/finance/statements"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// TestPlugin builds the plugin alone (always active, no configuration): it contributes its format
// to finance's extension point, dials nothing and has no agent tools.
func TestPlugin(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	cs := host.Contributions[statements.StatementFormat](b.Graph)
	if len(cs) != 1 || cs[0].Unit != "amex" || !slices.Equal(cs[0].Value.Keys(), []string{"amex"}) {
		t.Fatalf("contributions = %+v", cs)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

// read reads a file with the plugin's format alone (finance's readers, no pack).
func read(t *testing.T, filename string, data []byte) (string, statements.Statement, error) {
	t.Helper()
	f, err := Format()
	if err != nil {
		t.Fatal(err)
	}
	return statements.ReadStatement([]statements.StatementFormat{f}, filename, data)
}

// The digests finance's German catalogue golden recorded for this fixture while the layout was the
// German pack's (internal/finance/testdata/german_catalog.golden.json, "file:amex_de_aktivitaet.csv"):
// the plugin's format reads it to the same statement.
func TestSameStatementAsThePack(t *testing.T) {
	raw, err := os.ReadFile("testdata/statements.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]map[string]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for name, w := range want {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		format, st, err := read(t, name, data)
		if err != nil {
			t.Fatal(err)
		}
		j, _ := json.Marshal(st)
		sum := sha256.Sum256(j)
		if got := hex.EncodeToString(sum[:8]); format != w["format"] || got != w["statement"] {
			t.Errorf("%s: %s %s, want %s %s", name, format, got, w["format"], w["statement"])
		}
	}
}

// The American Express «Aktivität» CSV as the German online account downloads it (with
// «zusätzliche Transaktionsdetails»): comma-separated, DD/MM/YYYY dates, quoted amounts with a
// decimal comma and no thousands separator («860,00», «-2150,75»), purchases positive, payments and
// refunds negative, newest first, multi-line quoted addresses, references wrapped in single quotes
// (sometimes 23 digits without «AT»), padded descriptions, foreign spend in «Weitere Details», and
// the supplementary card (Zusatzkarte) of the spouse with its own «Konto #» in the same file.
// testdata/amex_de_aktivitaet.csv is synthetic (invented names and numbers) in that layout.
func TestAmexDEExportFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/amex_de_aktivitaet.csv")
	if err != nil {
		t.Fatal(err)
	}
	format, st, err := read(t, "activity.csv", data)
	if err != nil || format != "csv:amex" {
		t.Fatalf("read %s %v", format, err)
	}
	if st.Kind != statements.KindCard || st.AccountUID != "amex:10001" || !slices.Equal(st.AccountUIDs, []string{"amex:10001", "amex:20002"}) {
		t.Fatalf("statement = %+v %v", st.AccountUID, st.AccountUIDs)
	}
	want := []struct{ date, amount, name, ref string }{
		{"2026-12-20", "-58.40", "MUSTERMARKT 0815 MUSTERSTADT", "AT261000000000000000001"},
		{"2026-12-19", "-17.90", "BUCHHANDLUNG BEISPIEL MUSTERSTADT", "AT261000000000000000002"},
		{"2026-12-15", "-26.38", "DEMO GAMES 1234567 SEATTLE", "AT261000000000000000003"},
		{"2026-12-10", "29.99", "AMAZON.DE AMAZON.DE", "AT261000000000000000004"},
		{"2026-12-03", "-860.00", "BEISPIEL AIRLINES FRANKFURT", "AT261000000000000000005"},
		{"2026-11-16", "2150.75", "ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK", "10000000000000000000006"},
		{"2026-11-13", "-4.80", "PAYPAL *MUSTERVERLEIH 1234567890", "AT261000000000000000007"},
	}
	if len(st.Transactions) != len(want) {
		t.Fatalf("%d transactions", len(st.Transactions))
	}
	for i, w := range want {
		got := st.Transactions[i]
		if got.BookingDate.Format("2006-01-02") != w.date || got.Amount.StringFixed(2) != w.amount || got.Counterparty != w.name ||
			got.SourceTxID != w.ref {
			t.Errorf("row %d = %s %s %q %q, want %+v", i, got.BookingDate.Format("2006-01-02"), got.Amount.StringFixed(2),
				got.Counterparty, got.SourceTxID, w)
		}
	}
	if !strings.Contains(st.Transactions[2].Purpose, "Foreign Spend Amount: 30.00 US Dollars") {
		t.Errorf("foreign spend details = %q", st.Transactions[2].Purpose)
	}
	if addr, _ := st.Transactions[0].Raw["Adresse"].(string); addr != "MUSTERSTR. 1\nMUSTERSTADT" {
		t.Errorf("multi-line address = %q", addr)
	}
	// Windows-1252 (an export re-saved by a spreadsheet) reads the same.
	latin := []byte(strings.ReplaceAll(string(data), "Ü", "\xdc"))
	_, st2, err := read(t, "activity.csv", latin)
	if err != nil || st2.Transactions[5].Counterparty != want[5].name {
		t.Fatalf("cp1252 = %v %v", st2.Transactions, err)
	}
}

func TestAmexCSV(t *testing.T) {
	semicolon := "Datum;Beschreibung;Karteninhaber;Konto #;Betrag;Weitere Details;Erscheint auf Ihrer Abrechnung als;Adresse;Stadt;PLZ;Land;Betreff\n" +
		"03.11.2026;MUSTERMARKT ONLINE;MAX MUSTERMANN;-21004;1.024,99;;MUSTERMARKT.DE;;MUSTERSTADT;;LUXEMBURG;AT1\n" +
		"04.11.2026;GUTSCHRIFT MUSTERMARKT;MAX MUSTERMANN;-21004;-24,99;;MUSTERMARKT.DE;;;;;AT2\n"
	english := "Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Address,City/State,Zip Code,Country,Reference\n" +
		"11/03/2026,DEMO RIDE,MAX MUSTERMANN,-21004,23.40,,DEMO RIDE,,,,,'AT3'\n" +
		"11/05/2026,PAYMENT RECEIVED - THANK YOU,MAX MUSTERMANN,-21004,-500.00,,,,,,,'AT4'\n"
	for name, tc := range map[string]struct {
		data string
		want [][3]string // date, amount, counterparty
	}{
		"german semicolon": {semicolon, [][3]string{{"2026-11-03", "-1024.99", "MUSTERMARKT ONLINE"}, {"2026-11-04", "24.99", "GUTSCHRIFT MUSTERMARKT"}}},
		"english":          {english, [][3]string{{"2026-11-03", "-23.40", "DEMO RIDE"}, {"2026-11-05", "500.00", "PAYMENT RECEIVED - THANK YOU"}}},
	} {
		format, st, err := read(t, "activity.csv", []byte(tc.data))
		if err != nil || format != "csv:amex" {
			t.Fatalf("%s: read %s %v", name, format, err)
		}
		if st.IBAN != "" || st.AccountUID != "amex:21004" || st.Kind != statements.KindCard || st.BankName != "American Express" {
			t.Fatalf("%s: statement = %+v", name, st)
		}
		if len(st.Transactions) != len(tc.want) {
			t.Fatalf("%s: transactions = %+v", name, st.Transactions)
		}
		for i, w := range tc.want {
			got := st.Transactions[i]
			if got.BookingDate.Format("2006-01-02") != w[0] || got.Amount.StringFixed(2) != w[1] || got.Counterparty != w[2] {
				t.Errorf("%s: row %d = %s %s %q, want %v", name, i, got.BookingDate.Format("2006-01-02"), got.Amount.StringFixed(2),
					got.Counterparty, w)
			}
			if got.SourceTxID == "" || got.SourceTxID[0] == '\'' {
				t.Errorf("%s: row %d reference = %q", name, i, got.SourceTxID)
			}
		}
	}
}

// Slash dates: the German layout is DD/MM unless a second part above 12 proves MM/DD; the English
// one MM/DD unless a first part above 12 proves DD/MM.
func TestAmexSlashDates(t *testing.T) {
	for _, tc := range []struct{ data, want string }{
		{"Datum,Beschreibung,Karteninhaber,Konto #,Betrag\n05/11/2026,CAFE,MAX,-1,\"4,50\"\n10/11/2026,CAFE,MAX,-1,\"4,50\"\n", "2026-11-05"},
		{"Datum,Beschreibung,Karteninhaber,Konto #,Betrag\n11/05/2026,CAFE,MAX,-1,\"4,50\"\n11/25/2026,CAFE,MAX,-1,\"4,50\"\n", "2026-11-05"},
		{"Date,Description,Card Member,Account #,Amount\n11/05/2026,CAFE,MAX,-1,4.50\n11/10/2026,CAFE,MAX,-1,4.50\n", "2026-11-05"},
		{"Date,Description,Card Member,Account #,Amount\n25/11/2026,CAFE,MAX,-1,4.50\n03/11/2026,CAFE,MAX,-1,4.50\n", "2026-11-25"},
	} {
		_, st, err := read(t, "activity.csv", []byte(tc.data))
		if err != nil || st.Transactions[0].BookingDate.Format("2006-01-02") != tc.want {
			t.Errorf("%q: %+v %v", tc.data, st.Transactions, err)
		}
	}
}

// The three-column download (no extra details) is Amex only by its file name.
func TestAmexWeakHeader(t *testing.T) {
	data := []byte("Datum,Beschreibung,Betrag\n05.11.2026,REWE,\"12,30\"\n")
	format, st, err := read(t, "amex-aktivitaet.csv", data)
	if err != nil || format != "csv:amex" || len(st.Transactions) != 1 || st.Transactions[0].Amount.StringFixed(2) != "-12.30" ||
		st.AccountUID != "" {
		t.Fatalf("read %s %+v %v", format, st, err)
	}
	if format, _, err := read(t, "umsaetze.csv", data); err == nil && format == "csv:amex" {
		t.Fatal("a generic three-column CSV is not taken for Amex")
	}
}

// The XLSX twin: Excel date cells (serial numbers) and numeric amounts.
func TestAmexXLSX(t *testing.T) {
	x := excelize.NewFile()
	if err := x.SetSheetRow("Sheet1", "A1", &[]any{"Datum", "Beschreibung", "Karteninhaber", "Konto #", "Betrag"}); err != nil {
		t.Fatal(err)
	}
	if err := x.SetSheetRow("Sheet1", "A2", &[]any{time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC), "REWE", "MAX", "-21004", 12.3}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := x.Write(&buf); err != nil {
		t.Fatal(err)
	}
	format, st, err := read(t, "activity.xlsx", buf.Bytes())
	if err != nil || format != "xlsx:amex" || len(st.Transactions) != 1 || st.Transactions[0].BookingDate.Format("2006-01-02") != "2026-11-05" ||
		st.Transactions[0].Amount.StringFixed(2) != "-12.30" || st.AccountUID != "amex:21004" || st.Transactions[0].Raw["format"] != "xlsx:amex" {
		t.Fatalf("read %s %+v %v", format, st, err)
	}
}
