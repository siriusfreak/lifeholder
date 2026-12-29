package statements

import (
	"slices"
	"strings"
	"testing"

	finport "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

// Tests of the readers that moved here from internal/finance with them (roadmap F10b).

func TestBBANIBAN(t *testing.T) {
	for _, tc := range []struct {
		country       string
		code, account int
		bank, acct    string
		want          string
	}{
		{"DE", 8, 10, "12030000", "0000202051", "DE02120300000000202051"},
		{"DE", 8, 10, "37040044", "532013000", "DE89370400440532013000"},
		// Austria: five-digit bank code, eleven-digit account.
		{"AT", 5, 11, "19043", "234573201", "AT611904300234573201"},
		{"de", 8, 10, "12030000", "1", ""},
		{"DE", 8, 10, "12030000", "12345678901", ""},
	} {
		if got := bbanIBAN(tc.country, tc.code, tc.account, tc.bank, tc.acct); got != tc.want {
			t.Errorf("bbanIBAN(%s, %s, %s) = %q, want %q", tc.country, tc.bank, tc.acct, got, tc.want)
		}
	}
}

// The logical columns finance maps are exactly the profiles' schema.
func TestCSVColumnsAreTheSchema(t *testing.T) {
	var names []string
	for n := range csvColumns {
		names = append(names, n)
	}
	slices.Sort(names)
	want := slices.Sorted(slices.Values(finport.CSVColumns))
	if !slices.Equal(names, want) {
		t.Errorf("finance reads %v, the schema has %v", names, want)
	}
}

// TestCSVEngineExtensions: the sign column, YYYYMMDD days, positions and structured texts as a
// profile file states them, and the checks that refuse a broken one.
func TestCSVEngineExtensions(t *testing.T) {
	if l, ok := finport.DayLayout("YYYYMMDD"); !ok || l != "20060102" {
		t.Errorf("YYYYMMDD: %q %v", l, ok)
	}
	for _, bad := range []string{"YYYY-MMDD", "DDMM-YYYY", "YYYYMMMM"} {
		if _, ok := finport.DayLayout(bad); ok {
			t.Errorf("%s is a day layout", bad)
		}
	}
	if got := ibanOf("NL", "ABNA0417164300"); got != "NL91ABNA0417164300" {
		t.Errorf("ibanOf = %s", got)
	}
	if got := accountIBAN(&finport.CSVAccount{Country: "NL", Bank: "ABNA", Digits: 10}, "12345678901"); got != "" {
		t.Errorf("an account number longer than the digits: %s", got)
	}

	f := &finport.BankCSVFile{Entries: []finport.BankCSVProfile{{
		Bank: "Test", Separators: []string{";"}, Decimal: finport.DecimalComma, Dates: []string{"YYYYMMDD"},
		Signatures: [][]string{{"Datum", "Bedrag", "AfBij"}},
		Columns:    map[string][]string{"booking": {"Datum"}, "amount": {"Bedrag"}, "sign": {"AfBij"}},
		Sign:       &finport.CSVSign{Debit: []string{"D"}, Credit: []string{"C"}},
	}}}
	f.Entries[0].Key = "t"
	profiles, _, err := profilesFrom("t.yaml", f)
	if err != nil {
		t.Fatal(err)
	}
	st, err := profiles[0].parseRows(readCSV([]byte("Datum;Bedrag;AfBij\n20260301;-5,00;d\n20260302;7,00;C\n"), ';'))
	if err != nil || len(st.Transactions) != 2 || st.Transactions[0].Amount.String() != "-5" || st.Transactions[1].Amount.String() != "7" {
		t.Errorf("sign: %v %+v", err, st.Transactions)
	}
	if _, err := profiles[0].parseRows(readCSV([]byte("Datum;Bedrag;AfBij\n20260301;5,00;?\n"), ';')); err == nil {
		t.Error("an unknown sign value parses")
	}

	for _, tc := range []struct {
		name string
		edit func(p *finport.BankCSVProfile)
		want string
	}{
		{"sign without column", func(p *finport.BankCSVProfile) { delete(p.Columns, "sign") }, "sign needs a sign column"},
		{"column without sign", func(p *finport.BankCSVProfile) { p.Sign = nil }, "a sign column needs sign"},
		{"sign and invert", func(p *finport.BankCSVProfile) { p.Invert = true }, "exclude each other"},
		{"debit is credit", func(p *finport.BankCSVProfile) { p.Sign.Credit = []string{"d"} }, "both debit and credit"},
		{"positions and columns", func(p *finport.BankCSVProfile) { p.Positions = map[string]int{"booking": 0, "amount": 1}; p.Fields = 2 },
			"no signatures and no columns"},
		{"fields without positions", func(p *finport.BankCSVProfile) { p.Fields = 3 }, "fixed number of fields"},
		{"details without purpose", func(p *finport.BankCSVProfile) {
			p.Details = &finport.TextDetails{Slash: &finport.TextForm{Keys: []string{"NAME"}}}
		}, "details need a purpose column"},
		{"bad slash key", func(p *finport.BankCSVProfile) {
			p.Columns["purpose"] = []string{"X"}
			p.Details = &finport.TextDetails{Slash: &finport.TextForm{Keys: []string{"name"}, Fields: map[string]string{"counterparty": "NAME"}}}
		}, "not among the keys"},
	} {
		file := finport.BankCSVFile{Entries: []finport.BankCSVProfile{{
			Bank: "Test", Separators: []string{";"}, Decimal: finport.DecimalComma, Dates: []string{"YYYYMMDD"},
			Signatures: [][]string{{"Datum", "Bedrag", "AfBij"}},
			Columns:    map[string][]string{"booking": {"Datum"}, "amount": {"Bedrag"}, "sign": {"AfBij"}},
			Sign:       &finport.CSVSign{Debit: []string{"D"}, Credit: []string{"C"}},
		}}}
		e := &file.Entries[0]
		e.Key = "t"
		if err := finport.BankCSVKind.Check(&file); err != nil {
			t.Fatalf("%s: the base entry: %v", tc.name, err)
		}
		tc.edit(e)
		if err := finport.BankCSVKind.Check(&file); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestGermanIBAN(t *testing.T) {
	tests := []struct{ blz, acct, want string }{
		{"12030000", "0000202051", "DE02120300000000202051"},
		{"37040044", "532013000", "DE89370400440532013000"},
		{"1203000", "1", ""},
		{"12030000", "x", ""},
	}
	for _, tc := range tests {
		if got := bbanIBAN("DE", 8, 10, tc.blz, tc.acct); got != tc.want {
			t.Errorf("bbanIBAN(DE, %s, %s) = %q, want %q", tc.blz, tc.acct, got, tc.want)
		}
	}
}

func TestParseAmount(t *testing.T) {
	tests := []struct {
		in    string
		comma bool
		want  string
		ok    bool
	}{
		{"-1.240,00", true, "-1240.00", true},
		{"+54,12 €", true, "54.12", true},
		{"4120", true, "4120.00", true},
		{"-54.12", false, "-54.12", true},
		{"1,234.50", false, "1234.50", true},
		{"", true, "", false},
		{"abc", true, "", false},
	}
	for _, tc := range tests {
		got, err := parseAmount(tc.in, tc.comma)
		if (err == nil) != tc.ok || (tc.ok && got.StringFixed(2) != tc.want) {
			t.Errorf("parseAmount(%q) = %s %v", tc.in, got, err)
		}
	}
}
