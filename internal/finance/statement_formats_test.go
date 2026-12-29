package finance

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
)

// The plugins' statement formats in finance's tests (roadmap X7). The core does not import plugins
// (archtest); its tests read the formats' layouts from the plugins' folders, as they read the
// pack's YAML. American Express is data only, so it reads as in the build; PayPal's finish step is
// its plugin's Go code, so the tests use a stand-in (testPayPalFinish): the wallet's key and only
// the account currency's rows. What the real step does is the paypal plugin's tests'.
var pluginLayouts = []struct {
	path   string
	finish func(*Statement)
}{
	{"../../plugins/amex/statement.yaml", nil},
	{"../../plugins/paypal/statement.yaml", testPayPalFinish},
}

func testPayPalFinish(st *Statement) {
	st.AccountUID, st.AccountUIDs, st.AccountName = "paypal:test", []string{"paypal:test"}, "PayPal"
	st.Transactions = slices.DeleteFunc(st.Transactions, func(t RawTransaction) bool {
		return t.Currency != "" && t.Currency != st.Currency
	})
}

// pluginFormats are the formats the official build's plugins contribute, in their order.
func pluginFormats() ([]StatementFormat, error) {
	var out []StatementFormat
	for _, l := range pluginLayouts {
		data, err := os.ReadFile(l.path)
		if err != nil {
			return nil, err
		}
		f, err := NewStatementFormat(strings.TrimPrefix(l.path, "../../plugins/"), data, l.finish)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// useFormatsFor installs formats for the rest of the test and the plugins' after it.
func useFormatsFor(t *testing.T, formats ...StatementFormat) {
	t.Helper()
	if err := UseStatementFormats(formats...); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		fs, err := pluginFormats()
		if err == nil {
			err = UseStatementFormats(fs...)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
}

// The installed formats come after the pack's profiles, CSV before spreadsheet.
func TestStatementFormatsInstalled(t *testing.T) {
	if got := StatementFormatNames(); !slices.Equal(got, []string{"amex/statement.yaml: amex", "paypal/statement.yaml: paypal"}) {
		t.Fatalf("formats %v", got)
	}
	var ids []string
	for _, imp := range DefaultImporters() {
		ids = append(ids, imp.Format())
	}
	want := []string{"camt053", "mt940", "csv:dkb", "csv:dkb_legacy", "csv:ing", "csv:n26", "csv:sparkasse", "csv:commerzbank",
		"csv:amex", "csv:amex", "csv:paypal", "xlsx:amex"}
	if !slices.Equal(ids, want) {
		t.Errorf("importers %v, want %v", ids, want)
	}
}

// A format is checked as a pack's profiles are, names no finish step, and its keys are its own.
func TestStatementFormatRefuses(t *testing.T) {
	const head = "catalog: bank_csv\nschema: 1\nversion: 2026-12-27\nsource: {label: test}\nentries:\n"
	line := func(key, extra string) string {
		return fmt.Sprintf("  - {key: %s, bank: X, separators: [\";\"], decimal: comma, dates: [DD.MM.YYYY], "+
			"signatures: [[A, B]], columns: {booking: [A], amount: [B]}%s}\n", key, extra)
	}
	for name, tc := range map[string]struct{ data, want string }{
		"finish":       {head + line("x", ", finish: paypal"), `finish "paypal": a plugin's format brings its finish step in Go`},
		"another kind": {"catalog: merchants\n" + head[len("catalog: bank_csv\n"):] + "  - {key: x, name: X}\n", "x.yaml"},
		"no layout":    {head[:len(head)-len("entries:\n")] + "entries: []\n", "no layout"},
	} {
		if _, err := NewStatementFormat("x.yaml", []byte(tc.data), nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dkb, err := NewStatementFormat("dkb.yaml", []byte(head+line("dkb", "")), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := UseStatementFormats(dkb); err == nil || !strings.Contains(err.Error(), "the installed pack's statement profiles") {
		t.Errorf("a pack's key: %v", err)
	}
	fs, err := pluginFormats()
	if err != nil {
		t.Fatal(err)
	}
	if err := UseStatementFormats(fs[0], fs[0]); err == nil || !strings.Contains(err.Error(), `profile "amex" is in amex/statement.yaml too`) {
		t.Errorf("twice: %v", err)
	}
	if err := UseStatementFormats(StatementFormat{}); err == nil {
		t.Error("an empty format accepted")
	}
	if got := StatementFormatNames(); len(got) != 2 {
		t.Errorf("a refused call changed the formats: %v", got)
	}
}

// The composition root builds finance (New) before its Bind installs the plugins' formats: the
// module's uploads must read them all the same (a service that kept the importers of New's time
// would refuse an American Express or PayPal download).
func TestStatementFormatsAfterNew(t *testing.T) {
	useFormatsFor(t)
	m, err := New(Config{}, Deps{DB: nopDB{}, Publisher: events.NewOutbox(nil, &recordingInserter{}, clock.System{}),
		Jobs: &recordingInserter{}, Sealer: testSealer(t), Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	amex := []byte("Datum,Beschreibung,Betrag,Karteninhaber\n01.12.2026,Beispielladen,\"12,50\",A B\n")
	if _, err := m.svc.importers.Pick("aktivitaet.csv", amex); err == nil {
		t.Fatal("an American Express download read without its format")
	}
	fs, err := pluginFormats()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.UseStatementFormats(fs...); err != nil {
		t.Fatal(err)
	}
	imp, err := m.svc.importers.Pick("aktivitaet.csv", amex)
	if err != nil || imp.Format() != "csv:amex" {
		t.Fatalf("after UseStatementFormats: %v %v", imp, err)
	}
}
