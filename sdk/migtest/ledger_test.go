package migtest

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// The core's rule: a grandfathered part of fixed length, then "V after P" lines.
func TestLedgerProblemsCore(t *testing.T) {
	const (
		count = 122
		last  = "20270203010000"
	)
	opts := LedgerOptions{Grandfathered: count, GrandfatheredLast: last, AheadOfCalendar: true}
	// A ledger whose grandfathered part is valid, built from synthetic versions.
	base := make([]string, 0, count)
	t0 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for i := range count - 1 {
		base = append(base, t0.Add(time.Duration(i)*time.Hour).Format("20060102150405"))
	}
	base = append(base, last)
	filesOf := func(versions ...string) []string {
		out := make([]string, 0, len(versions))
		for _, v := range versions {
			out = append(out, v+"_platform_x.sql")
		}
		return out
	}
	// ledger renders versions.txt: the base lines, then the extra lines as given.
	ledger := func(lines ...string) string {
		return "# comment\n" + strings.Join(base, "\n") + "\n" + strings.Join(lines, "\n")
	}
	with := func(extra ...string) []string { return append(append([]string{}, base...), extra...) }
	const (
		a = "20270203020000" // branch A, merged first
		b = "20270203030000"
	)

	tests := []struct {
		name   string
		files  []string
		ledger string
		want   string // substring of one of the problems; "" for none
	}{
		{"grandfathered only", filesOf(base...), ledger(), ""},
		{"new above max, appended", filesOf(with(a)...), ledger(a + " after " + last), ""},
		{"two appended in turn", filesOf(with(a, b)...), ledger(a+" after "+last, b+" after "+a), ""},
		{"new file not in ledger", filesOf(with(a)...), ledger(), "missing from versions.txt"},
		{"new line without after", filesOf(with(a)...), ledger(a), "must read \"" + a + " after " + last},
		{"new below max appended", filesOf(with("20261127120000")...),
			ledger("20261127120000 after " + last), "comes after " + last},
		{"new below max inserted among grandfathered", filesOf(with("20261120043000")...),
			strings.Join(append(append(append([]string{}, base[:5]...), "20261120043000"), base[5:]...), "\n"),
			"entry 122 must stay"},
		// Branch B numbered b off the same main as A; A merged a, then B resolved the conflict at
		// the end of versions.txt. Whichever order it keeps, B's line points at the wrong parent.
		{"concurrent branches, conflict kept in version order", filesOf(with("20270203015000", a)...),
			ledger("20270203015000 after "+last, a+" after "+last),
			"must read \"" + a + " after 20270203015000"},
		{"concurrent branches, conflict kept in merge order", filesOf(with(b, a)...),
			ledger(b+" after "+last, a+" after "+last), "comes after " + b},
		{"merged file deleted", filesOf(base[1:]...), ledger(), "no migration has that version"},
		{"duplicate version", append(filesOf(base...), base[0]+"_tax_y.sql"), ledger(), "share version"},
		{"bad name", append(filesOf(base...), "2027_x.sql"), ledger(), "name is not"},
		{"bad timestamp", filesOf(with("20271399000000")...),
			ledger("20271399000000 after " + last), "not a timestamp"},
		{"bad line", filesOf(base...), ledger("20270203020000 below x"), "is neither"},
		{"after on a grandfathered line", filesOf(base...),
			strings.Replace(ledger(), base[3], base[3]+" after "+base[2], 1), "listed without"},
		// The core's versions run ahead of the calendar; that is allowed there.
		{"far future in the core", filesOf(with("29990101000000")...), ledger("29990101000000 after " + last), ""},
		// A file that moved to a pack keeps its line, marked.
		{"grandfathered file moved", filesOf(base[1:]...),
			strings.Replace(ledger(), base[0]+"\n", base[0]+" moved pack.de\n", 1), ""},
		{"later file moved", filesOf(base...), ledger(a + " after " + last + " moved pack.de"), ""},
		{"moved but still here", filesOf(base...),
			strings.Replace(ledger(), base[0]+"\n", base[0]+" moved pack.de\n", 1), "is still here"},
		{"moved to the core", filesOf(base[1:]...),
			strings.Replace(ledger(), base[0]+"\n", base[0]+" moved core\n", 1), "not a pack or plugin"},
		{"moved to a bad name", filesOf(base[1:]...),
			strings.Replace(ledger(), base[0]+"\n", base[0]+" moved de\n", 1), "not a pack or plugin"},
		{"moved line keeps the after rule", filesOf(base...), ledger(a + " moved pack.de"), "must read \"" + a + " after " + last},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries, got := ParseLedger(tc.ledger)
			got = append(got, LedgerProblems(tc.files, entries, opts)...)
			assertProblems(t, got, tc.want)
		})
	}
}

// A pack's or plugin's ledger: the "after" rule from its first line, versions by the clock.
func TestLedgerProblemsNewLedger(t *testing.T) {
	now := func() time.Time { return time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC) }
	opts := LedgerOptions{Now: now}
	const (
		a = "20270301100000"
		b = "20270301110000"
	)
	files := func(vs ...string) []string {
		var out []string
		for _, v := range vs {
			out = append(out, v+"_dhl_parcels.sql")
		}
		return out
	}
	tests := []struct {
		name, ledger string
		files        []string
		want         string
	}{
		{"empty", "", nil, ""},
		{"first line bare", a, files(a), ""},
		{"second line after the first", a + "\n" + b + " after " + a, files(a, b), ""},
		{"first line with after", a + " after 20270301000000", files(a), "must read \"" + a + "\""},
		{"two branches both added a first line", a + "\n" + b, files(a, b), "must read \"" + b + " after " + a},
		{"file not listed", "", files(a), "append \"" + a + "\""},
		{"tomorrow is fine", "20270302110000", files("20270302110000"), ""},
		{"ahead of the calendar", "20270401000000", files("20270401000000"), "lies in the future"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			entries, got := ParseLedger(tc.ledger)
			got = append(got, LedgerProblems(tc.files, entries, opts)...)
			assertProblems(t, got, tc.want)
		})
	}
}

func TestLedgerMovedLinesAgainstTheirSource(t *testing.T) {
	const v = "20261120060000"
	pack := fstest.MapFS{v + "_invest_broker.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")}}
	entries, problems := ParseLedger(v + " moved pack.de\n20261120070000")
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	core := []string{"20261120070000_tax_core.sql"}
	opts := LedgerOptions{Grandfathered: 2, GrandfatheredLast: "20261120070000", AheadOfCalendar: true}

	adopted := []int64{20261120060000}
	opts.Moved = []db.Source{{Name: "pack.de", FS: pack, Adopt: adopted}}
	assertProblems(t, LedgerProblems(core, entries, opts), "")
	opts.Moved = []db.Source{{Name: "pack.de", FS: fstest.MapFS{}, Adopt: adopted}}
	assertProblems(t, LedgerProblems(core, entries, opts), "pack.de has no file with that version")
	opts.Moved = []db.Source{{Name: "pack.de", FS: pack}}
	assertProblems(t, LedgerProblems(core, entries, opts), "pack.de does not adopt it")
	opts.Moved = []db.Source{{Name: "pack.nl", FS: pack, Adopt: adopted}}
	assertProblems(t, LedgerProblems(core, entries, opts), "not a known source")
}

func TestCheckLedgerReadsTheFiles(t *testing.T) {
	fsys := fstest.MapFS{
		"20270301100000_dhl_parcels.sql": {Data: []byte("-- +goose Up\nSELECT 1;\n")},
		"README.md":                      {Data: []byte("not a migration")},
	}
	r := &recorder{TB: t}
	CheckLedger(r, fsys, []byte("# the dhl ledger\n20270301100000\n"), LedgerOptions{AheadOfCalendar: true})
	if len(r.errs) > 0 {
		t.Fatalf("problems: %q", r.errs)
	}
	CheckLedger(r, fsys, nil, LedgerOptions{AheadOfCalendar: true})
	assertProblems(t, r.errs, "missing from versions.txt")
}

// assertProblems fails unless got is empty (want "") or one problem contains want.
func assertProblems(t *testing.T, got []string, want string) {
	t.Helper()
	if want == "" {
		if len(got) != 0 {
			t.Fatalf("problems = %q, want none", got)
		}
		return
	}
	if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, want) }) {
		t.Fatalf("problems = %q, want one containing %q", got, want)
	}
}

// recorder is a testing.TB that keeps the errors a check reports instead of failing.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Error(args ...any) { r.errs = append(r.errs, fmt.Sprint(args...)) }

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *recorder) Helper() {}
