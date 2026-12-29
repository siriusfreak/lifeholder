package migtest

import (
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// LedgerOptions parameterise CheckLedger for one ledger. The zero value is a new pack's or
// plugin's ledger: no grandfathered part, versions from the UTC clock.
type LedgerOptions struct {
	// Grandfathered is the number of leading lines listed without "after": the versions merged
	// before the ledger rule existed (the core: 122). GrandfatheredLast is the version of the last
	// of them; an entry inserted among them shifts it and fails.
	Grandfathered     int
	GrandfatheredLast string
	// AheadOfCalendar allows versions in the future. Only the core needs it: its versions ran
	// ahead of the calendar before the rule (ADR 0003 §6); every other ledger numbers by the UTC
	// clock, so a version more than a day ahead of now is a mistake.
	AheadOfCalendar bool
	// Moved are the sources that "V moved <source>" lines may point at, so such a line is checked
	// against the source it names: that source has the file and adopts its version (Source.Adopt;
	// without it every database that applied the file as a core migration would run it again).
	// Nil skips that check (a plugin ledger never has moved lines).
	Moved []db.Source
	// Now is the clock for the future-version check; time.Now when nil.
	Now func() time.Time
}

var (
	migrationName = regexp.MustCompile(`^(\d{14})_[a-z0-9]+(?:_[a-z0-9]+)*\.sql$`)
	// ledgerLine is a grandfathered line ("V") or a later one ("V after P"), either of them
	// optionally marked "moved <source>" when the file went to another ledger (ADR 0003 §4).
	ledgerLine = regexp.MustCompile(`^(\d{14})(?: after (\d{14}))?(?: moved (\S+))?$`)
)

// LedgerEntry is one line of a versions.txt: a version, the version of the line it was appended
// to (after the grandfathered part), and the source its file moved to, if it did.
type LedgerEntry struct {
	Line                  int
	Version, After, Moved string
}

// ParseLedger reads a versions.txt: one entry per line, blank lines and # comments skipped.
func ParseLedger(text string) (entries []LedgerEntry, problems []string) {
	n := 0
	for line := range strings.Lines(text) {
		n++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := ledgerLine.FindStringSubmatch(line)
		if m == nil {
			problems = append(problems, fmt.Sprintf("versions.txt line %d: %q is neither \"<version>\" nor \"<version> after <version>\" (optionally followed by \"moved <source>\")", n, line))
			continue
		}
		entries = append(entries, LedgerEntry{Line: n, Version: m[1], After: m[2], Moved: m[3]})
	}
	return entries, problems
}

// LedgerProblems returns the problems with a ledger's migration files (names at the root of its
// directory) against its versions.txt entries in merge order.
//
// Production applies migrations in the order they were merged, and goose runs with out-of-order
// allowed, so a file whose version sorts below an applied one still runs there, last; a fresh
// database runs the same file in version order, before the newer ones, and the two schemas can
// differ. Every new version therefore goes above the newest merged one of its ledger.
//
// Sorting alone records no history: a ledger that is strictly increasing and matches the files is
// just the sorted file list, so two branches that each append a version and resolve the conflict
// by keeping both lines in order would pass, the lower one having merged second. Every line after
// the grandfathered part therefore names the line it was appended to ("V after P", P the line
// above). Two branches that both append name the same P, so whatever order the merge keeps, one
// line's P is not the line above it and the check fails until the later branch renumbers above
// the other and points at it.
//
// A line marked "moved <source>" keeps its place and its rules; its file is no longer in this
// ledger's directory but in the other source's.
func LedgerProblems(files []string, ledger []LedgerEntry, opts LedgerOptions) []string {
	var problems []string
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	horizon := now().UTC().Add(24 * time.Hour)
	fileVersions := map[string]string{}
	for _, f := range files {
		m := migrationName.FindStringSubmatch(f)
		if m == nil {
			problems = append(problems, fmt.Sprintf("%s: name is not YYYYMMDDHHMMSS_<module>_<what>.sql", f))
			continue
		}
		v := m[1]
		if _, err := time.Parse("20060102150405", v); err != nil {
			problems = append(problems, fmt.Sprintf("%s: version %s is not a timestamp", f, v))
		}
		if prev, ok := fileVersions[v]; ok {
			problems = append(problems, fmt.Sprintf("%s and %s share version %s", prev, f, v))
			continue
		}
		fileVersions[v] = f
	}

	newest := ""
	for _, e := range ledger {
		newest = max(newest, e.Version)
	}
	inLedger := map[string]bool{}
	last := ""
	for i, e := range ledger {
		v := e.Version
		prev := ""
		if i > 0 {
			prev = ledger[i-1].Version
		}
		switch {
		case inLedger[v]:
			problems = append(problems, fmt.Sprintf("versions.txt line %d: %s is listed twice", e.Line, v))
		case v <= last:
			problems = append(problems, fmt.Sprintf("versions.txt line %d: %s comes after %s; a new migration's version must be above every merged one (renumber the new file above %s and append it at the end)", e.Line, v, last, newest))
		}
		switch {
		case i < opts.Grandfathered && e.After != "":
			problems = append(problems, fmt.Sprintf("versions.txt line %d: the first %d versions are listed without \"after\"", e.Line, opts.Grandfathered))
		case i >= opts.Grandfathered && e.After != prev:
			want := v + " after " + prev
			if prev == "" {
				want = v
			}
			problems = append(problems, fmt.Sprintf("versions.txt line %d: %q must read %q (the line above); another migration was merged after this one was numbered: renumber it above the last line and append \"<new> after <last>\"", e.Line, strings.TrimSpace(v+" after "+e.After), want))
		}
		if !opts.AheadOfCalendar && i >= opts.Grandfathered {
			if t, err := time.Parse("20060102150405", v); err == nil && t.After(horizon) {
				problems = append(problems, fmt.Sprintf("versions.txt line %d: %s lies in the future; this ledger numbers its versions by the UTC clock (ADR 0003 §6)", e.Line, v))
			}
		}
		inLedger[v] = true
		last = max(last, v)
		if e.Moved != "" {
			problems = append(problems, movedProblems(e, fileVersions[v], opts.Moved)...)
			continue
		}
		if _, ok := fileVersions[v]; !ok {
			problems = append(problems, fmt.Sprintf("versions.txt lists %s but no migration has that version; a merged migration is never renamed or deleted (a file moved to another ledger is marked \"%s moved <source>\")", v, v))
		}
	}
	if opts.Grandfathered > 0 && (len(ledger) < opts.Grandfathered || ledger[opts.Grandfathered-1].Version != opts.GrandfatheredLast) {
		problems = append(problems, fmt.Sprintf("versions.txt: entry %d must stay %s; versions merged before it are fixed, new ones are appended after the last line", opts.Grandfathered, opts.GrandfatheredLast))
	}
	for _, f := range files {
		if m := migrationName.FindStringSubmatch(f); m != nil && !inLedger[m[1]] {
			want := m[1] + " after " + last
			if last == "" {
				want = m[1]
			}
			problems = append(problems, fmt.Sprintf("%s is missing from versions.txt: number it above %s (the last line) and append %q", f, cmpOr(last, "every merged version"), want))
		}
	}
	return problems
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// movedProblems checks a "V moved S" line: the file left this ledger, and S (when known) has it
// and adopts its version.
func movedProblems(e LedgerEntry, here string, sources []db.Source) []string {
	var problems []string
	if _, err := db.LedgerTable(e.Moved); err != nil || e.Moved == db.CoreSourceName {
		problems = append(problems, fmt.Sprintf("versions.txt line %d: %s moved to %q, which is not a pack or plugin source name", e.Line, e.Version, e.Moved))
		return problems
	}
	if here != "" {
		problems = append(problems, fmt.Sprintf("versions.txt line %d: %s is marked moved to %s, but %s is still here: move the file, do not copy it", e.Line, e.Version, e.Moved, here))
	}
	if sources == nil {
		return problems
	}
	i := slices.IndexFunc(sources, func(s db.Source) bool { return s.Name == e.Moved })
	if i < 0 {
		return append(problems, fmt.Sprintf("versions.txt line %d: %s moved to %s, which is not a known source", e.Line, e.Version, e.Moved))
	}
	versions, err := db.Versions(sources[i].FS)
	if err != nil {
		return append(problems, fmt.Sprintf("versions.txt line %d: source %s: %v", e.Line, e.Moved, err))
	}
	v, _ := strconv.ParseInt(e.Version, 10, 64)
	if _, found := versions[v]; !found {
		problems = append(problems, fmt.Sprintf("versions.txt line %d: %s moved to %s, but %s has no file with that version", e.Line, e.Version, e.Moved, e.Moved))
	}
	if !slices.Contains(sources[i].Adopt, v) {
		problems = append(problems, fmt.Sprintf("versions.txt line %d: %s moved to %s, but %s does not adopt it (Source.Adopt): every database that applied it as a core migration would run it again", e.Line, e.Version, e.Moved, e.Moved))
	}
	return problems
}

// CheckLedger fails t for every problem of the ledger: the *.sql files at the root of fsys against
// ledger, the text of its versions.txt (ADR 0003 §6). The core's archtest and every pack's and
// plugin's tests run it, the latter with the zero LedgerOptions.
func CheckLedger(t testing.TB, fsys fs.FS, ledger []byte, opts LedgerOptions) {
	t.Helper()
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	entries, problems := ParseLedger(string(ledger))
	for _, p := range append(problems, LedgerProblems(files, entries, opts)...) {
		t.Error(p)
	}
}
