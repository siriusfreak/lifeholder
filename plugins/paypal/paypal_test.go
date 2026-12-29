package paypal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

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
	if len(cs) != 1 || cs[0].Unit != "paypal" || !slices.Equal(cs[0].Value.Keys(), []string{"paypal"}) {
		t.Fatalf("contributions = %+v", cs)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

func read(t *testing.T, filename string, data []byte) (string, statements.Statement, error) {
	t.Helper()
	f, err := Format()
	if err != nil {
		t.Fatal(err)
	}
	return statements.ReadStatement([]statements.StatementFormat{f}, filename, data)
}

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/paypal_aktivitaeten.csv")
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The digest finance's German catalogue golden recorded for the fixture while the layout was the
// German pack's and the finish step finance's ("file:paypal_aktivitaeten.csv" in
// internal/finance/testdata/german_catalog.golden.json before roadmap X7): the plugin reads it to
// the same statement.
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

func TestPayPalCSV(t *testing.T) {
	data := fixture(t)
	format, st, err := read(t, "Download.CSV", data)
	if err != nil || format != "csv:paypal" {
		t.Fatalf("read %s %v", format, err)
	}
	if st.Kind != statements.KindWallet || st.BankName != "PayPal" || !strings.HasPrefix(st.AccountUID, "paypal:") ||
		strings.Contains(st.AccountUID, "example") || len(st.AccountUID) != len("paypal:")+16 {
		t.Fatalf("statement = %+v", st)
	}
	type row struct{ amount, name, kind, ref string }
	var got []row
	for _, x := range st.Transactions {
		got = append(got, row{x.Amount.StringFixed(2), x.Counterparty, x.BankTxCode, x.SourceTxID})
	}
	want := []row{
		{"-89.00", "Musikhaus Thomann GmbH", "Allgemeine Zahlung", "1AA11111AA1111111"},
		{"89.00", "", "Allgemeine Abbuchung – Bankkonto", "2BB22222BB2222222"},
		// USD rows are left out; the EUR conversion carries the purchase's name.
		{"-18.42", "Steam Games Ltd.", "Allgemeine Währungsumrechnung", "9JJ99999JJ9999999"},
		{"18.42", "", "Allgemeine Abbuchung – Bankkonto", "0KK00000KK0000000"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %+v", got)
	}
	if !strings.Contains(st.Transactions[2].Purpose, "Game") {
		t.Errorf("conversion purpose = %q", st.Transactions[2].Purpose)
	}
	// The same account's next download has the same key.
	if _, st2, _ := read(t, "Download.CSV", data); st2.AccountUID != st.AccountUID {
		t.Fatal("account key not stable")
	}
}

// The import keeps no e-mail address, delivery address or phone in the stored raw row.
func TestPayPalRawMinimised(t *testing.T) {
	_, st, err := read(t, "Download.CSV", fixture(t))
	if err != nil || len(st.Transactions) == 0 {
		t.Fatalf("read = %v", err)
	}
	for _, x := range st.Transactions {
		for k, v := range x.Raw {
			s, _ := v.(string)
			if strings.Contains(k, "E-Mail") || strings.Contains(k, "Adress") || k == "Telefon" || k == "PLZ" ||
				k == "Ort" || strings.Contains(s, "@") {
				t.Fatalf("raw keeps %q = %q", k, s)
			}
		}
		if x.Raw["Transaktionscode"] == nil {
			t.Fatal("raw lost the booking's own columns")
		}
	}
}

// Without any address the key is the file's.
func TestFinishWithoutAddress(t *testing.T) {
	st := statements.Statement{Currency: "EUR"}
	Finish(&st)
	if st.AccountUID != "paypal:file" || !slices.Equal(st.AccountUIDs, []string{"paypal:file"}) || st.AccountName != "PayPal" {
		t.Fatalf("statement = %+v", st)
	}
}
