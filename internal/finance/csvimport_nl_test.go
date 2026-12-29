package finance

import (
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// dutchData is the Dutch pack's data folder; its statement fixtures are in packs/nl/testdata (all
// synthetic).
const (
	dutchData     = "../../packs/nl/data"
	dutchFixtures = "../../packs/nl/testdata/"
)

// dutchCatalogs loads the Dutch pack's finance/ and merchants/ catalogues as the pack registry
// would (germanCatalogs for the Dutch pack).
func dutchCatalogs(t *testing.T) *catalog.Set {
	t.Helper()
	fsys := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS(dutchData), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasPrefix(p, "finance/") || strings.HasPrefix(p, "merchants/")) {
			return err
		}
		b, err := fs.ReadFile(os.DirFS(dutchData), p)
		fsys[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	set, err := catalog.Kinds.Load(fsys, "data/")
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// importDutch picks and parses a Dutch fixture with the Dutch catalogues installed.
func importDutch(t *testing.T, name string) (string, Statement) {
	t.Helper()
	data, err := os.ReadFile(dutchFixtures + name)
	if err != nil {
		t.Fatal(err)
	}
	imp, err := DefaultImporters().Pick(name, data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	st, err := imp.Parse(data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return imp.Format(), st
}

type nlTx struct {
	day, amount, counterparty, iban, purpose, creditor, mandate, e2e, code string
}

func checkTxs(t *testing.T, name string, st Statement, want []nlTx) {
	t.Helper()
	if len(st.Transactions) != len(want) {
		t.Fatalf("%s: %d transactions, want %d: %+v", name, len(st.Transactions), len(want), st.Transactions)
	}
	for i, w := range want {
		tx := st.Transactions[i]
		got := nlTx{tx.BookingDate.Format("2006-01-02"), tx.Amount.StringFixed(2), tx.Counterparty, tx.CounterpartyIBAN,
			tx.Purpose, tx.CreditorID, tx.MandateRef, tx.EndToEndID, tx.BankTxCode}
		if w.code == "-" {
			got.code, w.code = "", ""
		}
		if got != w {
			t.Errorf("%s row %d:\n got %+v\nwant %+v", name, i+1, got, w)
		}
	}
}

// TestDutchStatements: the ING CSV (unsigned amounts and «Af Bij», YYYYMMDD days, labelled
// «Mededelingen»), the ABN AMRO TAB file (no header, positional columns, a bare account number,
// the /TRTP/ and the labelled descriptions) and ABN AMRO MT940 (/TRTP/ in :86:) read with the
// Dutch pack's catalogues (roadmap §11, NL-0).
func TestDutchStatements(t *testing.T) {
	useCatalogsFor(t, dutchCatalogs(t))

	format, st := importDutch(t, "ing.csv")
	if format != "csv:ing" || st.IBAN != "NL20INGB0001234567" || st.BankName != "ING" {
		t.Errorf("ing: %s, IBAN %s, bank %s", format, st.IBAN, st.BankName)
	}
	checkTxs(t, "ing", st, []nlTx{
		{"2026-01-02", "-45.67", "Albert Heijn 1234", "",
			"Pasvolgnr: 001 02-01-2026 12:34 Transactie: A1B2C3 Term: 12345678 Valutadatum: 02-01-2026", "", "", "", "Betaalautomaat"},
		{"2026-01-25", "3150.00", "Voorbeeld B.V.", "NL44RABO0123456789", "Salaris januari 2026", "", "", "REF-0001", "Overschrijving"},
		{"2026-01-28", "-1250.00", "Woningstichting Voorbeeld", "NL02ABNA0123456789", "Huur februari 2026",
			"NL98ZZZ999999999999", "M-2026-1", "E2E-77", "Incasso"},
	})
	// The same export with semicolons.
	data, _ := os.ReadFile(dutchFixtures + "ing.csv")
	semi := []byte(strings.ReplaceAll(string(data), `","`, `";"`))
	imp, err := DefaultImporters().Pick("NL20INGB0001234567_01-01-2026_31-01-2026.csv", semi)
	if err != nil || imp.Format() != "csv:ing" {
		t.Fatalf("ing with semicolons: %v %v", imp, err)
	}
	if st2, err := imp.Parse(semi); err != nil || len(st2.Transactions) != 3 || !st2.Transactions[2].Amount.Equal(st.Transactions[2].Amount) {
		t.Errorf("ing with semicolons: %v %+v", err, st2.Transactions)
	}

	format, st = importDutch(t, "TXT260131.TAB")
	if format != "csv:abnamro_tab" || st.IBAN != "NL91ABNA0417164300" || st.BankName != "ABN AMRO" {
		t.Errorf("abn amro tab: %s, IBAN %s, bank %s", format, st.IBAN, st.BankName)
	}
	checkTxs(t, "abn amro tab", st, []nlTx{
		{"2026-01-02", "-45.67", "", "", "BEA NR:AB1234 02.01.26/12.34 Albert Heijn 1234,PAS001", "", "", "", ""},
		{"2026-01-25", "3150.00", "Voorbeeld B.V.", "NL44RABO0123456789", "Salaris januari 2026", "", "", "REF-0001", "SEPA OVERBOEKING"},
		{"2026-01-28", "-1250.00", "Woningstichting Voorbeeld", "NL02ABNA0123456789", "Huur februari 2026",
			"NL98ZZZ999999999999", "M-2026-1", "", "SEPA Incasso algemeen doorlopend"},
		{"2026-01-30", "-25.00", "Webwinkel BV", "NL51ABNA0123456780", "Bestelling 1234", "", "",
			"30-01-2026 10:00 0030001234567890", "SEPA iDEAL"},
	})
	if v := st.Transactions[1].ValueDate; v == nil || v.Format("20060102") != "20260125" {
		t.Errorf("abn amro tab: value date %v", v)
	}

	format, st = importDutch(t, "abnamro.sta")
	if format != string(TxMT940) || st.IBAN != "NL91ABNA0417164300" {
		t.Errorf("abn amro mt940: %s, IBAN %s", format, st.IBAN)
	}
	checkTxs(t, "abn amro mt940", st, []nlTx{
		{"2026-01-25", "3150.00", "Voorbeeld B.V.", "NL44RABO0123456789", "Salaris januari 2026", "", "", "REF-0001", "-"},
		{"2026-01-28", "-1250.00", "Woningstichting Voorbeeld", "NL02ABNA0123456789", "Huur februari 2026",
			"NL98ZZZ999999999999", "M-2026-1", "", "-"},
	})

	// The Rabobank fixture still reads, and no Dutch profile claims a German export.
	if format, _ := importDutch(t, "rabobank.csv"); format != "csv:rabobank" {
		t.Errorf("rabobank: %s", format)
	}
	if _, err := DefaultImporters().Pick("x.csv", []byte("Buchungstag;Wertstellung;Betrag\n01.01.2026;01.01.2026;-1,00\n")); err == nil {
		t.Error("a German CSV is picked by a Dutch profile")
	}
}
