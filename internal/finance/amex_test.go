package finance

import (
	"bytes"
	"context"
	"testing"

	"github.com/xuri/excelize/v2"
)

// The readers on the amex plugin's layout (statement_formats_test.go): its own tests are the
// plugin's (plugins/amex); these are the ones that need finance's insides or its database.

// formatProfile is the installed format's profile key with the separator comma.
func formatProfile(t *testing.T, key string, comma rune) CSVImporter {
	t.Helper()
	for _, f := range statementFormats() {
		for _, imp := range f.Layouts().CSV() {
			if c := imp.(CSVImporter); c.Format() == "csv:"+key && c.Separator() == comma {
				return c
			}
		}
	}
	t.Fatalf("no installed profile %s%c", key, comma)
	return CSVImporter{}
}

func TestAmexCSV(t *testing.T) {
	is := DefaultImporters()
	semicolon := "Datum;Beschreibung;Karteninhaber;Konto #;Betrag;Weitere Details;Erscheint auf Ihrer Abrechnung als;Adresse;Stadt;PLZ;Land;Betreff\n" +
		"03.11.2026;AMAZON MARKETPLACE;MAX MUSTERMANN;-21004;1.024,99;;AMAZON.DE;;LUXEMBOURG;;LUXEMBURG;AT1\n" +
		"04.11.2026;GUTSCHRIFT AMAZON;MAX MUSTERMANN;-21004;-24,99;;AMAZON.DE;;;;;AT2\n"
	english := "Date,Description,Card Member,Account #,Amount,Extended Details,Appears On Your Statement As,Address,City/State,Zip Code,Country,Reference\n" +
		"11/03/2026,UBER TRIP,MAX MUSTERMANN,-21004,23.40,,UBER,,,,,'AT3'\n" +
		"11/05/2026,PAYMENT RECEIVED - THANK YOU,MAX MUSTERMANN,-21004,-500.00,,,,,,,'AT4'\n"
	tests := []struct {
		name, data string
		want       [][3]string // date, amount, counterparty
	}{
		{"german comma", amexCSV, [][3]string{{"2026-11-08", "500.00", "ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK"},
			{"2026-11-02", "-320.50", "LUFTHANSA FRANKFURT"}, {"2026-11-01", "-179.50", "REWE MARKT BERLIN"}}},
		{"german semicolon", semicolon, [][3]string{{"2026-11-03", "-1024.99", "AMAZON MARKETPLACE"},
			{"2026-11-04", "24.99", "GUTSCHRIFT AMAZON"}}},
		{"english", english, [][3]string{{"2026-11-03", "-23.40", "UBER TRIP"}, {"2026-11-05", "500.00", "PAYMENT RECEIVED - THANK YOU"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			imp, err := is.Pick("activity.csv", []byte(tc.data))
			if err != nil || imp.Format() != "csv:amex" {
				t.Fatalf("picked %v %v", imp, err)
			}
			st, err := imp.Parse([]byte(tc.data))
			if err != nil {
				t.Fatal(err)
			}
			if st.IBAN != "" || st.AccountUID != "amex:21004" || st.Kind != KindCard || st.BankName != "American Express" {
				t.Fatalf("statement = %+v", st)
			}
			if len(st.Transactions) != len(tc.want) {
				t.Fatalf("transactions = %+v", st.Transactions)
			}
			for i, w := range tc.want {
				got := st.Transactions[i]
				if got.BookingDate.Format("2006-01-02") != w[0] || got.Amount.StringFixed(2) != w[1] || got.Counterparty != w[2] {
					t.Errorf("row %d = %s %s %q, want %v", i, got.BookingDate.Format("2006-01-02"), got.Amount.StringFixed(2),
						got.Counterparty, w)
				}
				if got.SourceTxID == "" || got.SourceTxID[0] == '\'' {
					t.Errorf("row %d reference = %q", i, got.SourceTxID)
				}
			}
		})
	}
	// DD/MM when a day above 12 proves it.
	ddmm := "Date,Description,Card Member,Account #,Amount\n25/11/2026,CAFE,MAX,-1,4.50\n03/11/2026,CAFE,MAX,-1,4.50\n"
	st, err := formatProfile(t, "amex", ',').Parse([]byte(ddmm))
	if err != nil || st.Transactions[1].BookingDate.Format("2006-01-02") != "2026-11-03" {
		t.Fatalf("dd/mm = %+v %v", st.Transactions, err)
	}
}

func TestAmexXLSX(t *testing.T) {
	x := excelize.NewFile()
	rows := [][]any{
		{"Aktivität"},
		{},
		{"Datum", "Beschreibung", "Karteninhaber", "Konto #", "Betrag", "Weitere Details", "Erscheint auf Ihrer Abrechnung als", "Betreff"},
		{"02.11.2026", "LUFTHANSA FRANKFURT", "MAX MUSTERMANN", "-21004", "320,50", "Flugticket", "LUFTHANSA", "AT2330600330000102"},
		{"08.11.2026", "ZAHLUNG ERHALTEN", "MAX MUSTERMANN", "-21004", "-500,00", "", "", "AT2331500350000101"},
	}
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := x.SetSheetRow("Sheet1", cell, &r); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := x.Write(&buf); err != nil {
		t.Fatal(err)
	}
	imp, err := DefaultImporters().Pick("activity.xlsx", buf.Bytes())
	if err != nil || imp.Format() != "xlsx:amex" {
		t.Fatalf("picked %v %v", imp, err)
	}
	st, err := imp.Parse(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if st.AccountUID != "amex:21004" || len(st.Transactions) != 2 || st.Transactions[0].Amount.StringFixed(2) != "-320.50" ||
		st.Transactions[1].Amount.StringFixed(2) != "500.00" || st.Transactions[0].Raw["format"] != "xlsx:amex" {
		t.Fatalf("statement = %+v", st)
	}
	if _, err := imp.Parse([]byte("PK\x03\x04garbage")); err == nil {
		t.Fatal("broken xlsx parsed")
	}
	// Stored like any statement (the import format allows xlsx:).
	f := newFixture(t)
	im, created, err := f.svc.Import(context.Background(), f.hh.A, ImportInput{Filename: "activity.xlsx", Data: buf.Bytes()})
	if err != nil || !created || im.Format != "xlsx:amex" || im.Imported != 2 {
		t.Fatalf("import = %+v %v %v", im, created, err)
	}
}
