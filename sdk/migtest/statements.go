package migtest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// forbidden are the statements no pack or plugin SQL may contain (ADR 0003 §3.5): each would let
// a unit's migration step around row-level security or the four roles. They are looked for in the
// code and in string literals, so EXECUTE '…' does not hide them. Besides the ADR's list, a unit
// may not redefine, alter or drop the core's lh_* helpers: every RLS policy calls
// lh_household_id() and lh_user_id(), and lh_enable_rls writes the policies, so replacing one
// (CREATE OR REPLACE needs no SECURITY DEFINER) would undo the isolation of every table at once.
var forbidden = []struct {
	re   *regexp.Regexp
	what string
}{
	{regexp.MustCompile(`\bsecurity definer\b`), "SECURITY DEFINER"},
	{regexp.MustCompile(`\bbypassrls\b`), "BYPASSRLS"},
	{regexp.MustCompile(`\bcreate (?:role|user|group)\b`), "CREATE ROLE"},
	{regexp.MustCompile(`\balter default privileges\b`), "ALTER DEFAULT PRIVILEGES"},
	{regexp.MustCompile(`\bdisable row level security\b`), "DISABLE ROW LEVEL SECURITY"},
	{regexp.MustCompile(`\bcreate schema\b`), "CREATE SCHEMA"},
	{regexp.MustCompile(`\b(?:create (?:or replace )?|alter |drop )(?:function|procedure) (?:if exists )?(?:public\.)?lh_`),
		"a definition of the core's lh_* helpers (CREATE OR REPLACE, ALTER or DROP FUNCTION lh_…)"},
}

// forceRLS finds ALTER TABLE statements and, in the rest of each up to its semicolon, the FORCE
// switches of row-level security.
var (
	alterTableStmt = regexp.MustCompile(`\balter table (?:if exists )?(?:only )?(` + ident + `)([^;]*)`)
	forceSwitch    = regexp.MustCompile(`\b(no )?force row level security\b`)
)

// StatementProblems checks the statements of one source's files:
//   - every ALTER TABLE t NO FORCE ROW LEVEL SECURITY is followed, in the same file and goose
//     section, by ALTER TABLE t FORCE ROW LEVEL SECURITY (ADR 0011 §2): a backfill lifts FORCE
//     for its statement only. This holds for the core too;
//   - a pack's or plugin's files contain none of the forbidden statements (ADR 0003 §3.5), nor
//     redefine the core's lh_* helper functions.
//
// Writes to another source's tables are ReferenceProblems' part.
func StatementProblems(s db.Source) []string {
	files, err := readSQLFiles(s.FS)
	if err != nil {
		return []string{fmt.Sprintf("source %s: %v", s.Name, err)}
	}
	var problems []string
	for _, f := range files {
		for name, sec := range map[string]section{"Up": f.up, "Down": f.down} {
			problems = append(problems, forcePairProblems(f.name, name, sec)...)
			if s.Name == db.CoreSourceName {
				continue
			}
			for _, fb := range forbidden {
				if m := fb.re.FindStringIndex(sec.code); m != nil {
					problems = append(problems, fmt.Sprintf("%s:%d: %s contains %s, which a pack or plugin migration may not use (ADR 0003 §3)",
						f.name, sec.lineAt(m[0]), s.Name, fb.what))
					continue
				}
				for _, lit := range sec.literals {
					if fb.re.MatchString(strings.Join(strings.Fields(strings.ToLower(lit)), " ")) {
						problems = append(problems, fmt.Sprintf("%s: %s contains %s in a string literal (dynamic SQL), which a pack or plugin migration may not use (ADR 0003 §3)",
							f.name, s.Name, fb.what))
						break
					}
				}
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// forcePairProblems reports every NO FORCE of a section without a later FORCE on the same table.
func forcePairProblems(file, name string, sec section) []string {
	open := map[string][]int{} // table -> lines of NO FORCE not yet closed
	for _, m := range alterTableStmt.FindAllStringSubmatchIndex(sec.code, -1) {
		table := tableName(sec.code[m[2]:m[3]])
		rest := sec.code[m[4]:m[5]]
		for _, sw := range forceSwitch.FindAllStringSubmatchIndex(rest, -1) {
			if sw[2] >= 0 {
				open[table] = append(open[table], sec.lineAt(m[4]+sw[0]))
			} else if len(open[table]) > 0 {
				open[table] = open[table][1:]
			}
		}
	}
	var problems []string
	for _, table := range slices.Sorted(maps.Keys(open)) {
		for _, line := range open[table] {
			problems = append(problems, fmt.Sprintf("%s:%d: ALTER TABLE %s NO FORCE ROW LEVEL SECURITY has no matching FORCE later in the %s section; lift FORCE only around the backfill statement (ADR 0011 §2)",
				file, line, table, name))
		}
	}
	return problems
}

// CheckStatements fails t for every StatementProblems problem.
func CheckStatements(t testing.TB, s db.Source) {
	t.Helper()
	for _, p := range StatementProblems(s) {
		t.Error(p)
	}
}

// SystemColumnsHeader is the header key of the columns a file grants lifeholder_system beyond the
// fan-out columns: "-- +lh system-columns: status, due_at" (ADR 0003 §3.3).
const SystemColumnsHeader = "system-columns"

// fanoutColumns are what the BYPASSRLS system role may always read of a table with an owner
// (§9.1): enough to enumerate rows and enqueue scoped jobs, nothing of their content.
var fanoutColumns = []string{"id", "owner_id", "household_id"}

var (
	grantStmt    = regexp.MustCompile(`\bgrant ([^;]*?) on (?:table )?(` + ident + `) to ([^;]*)`)
	selectCols   = regexp.MustCompile(`\bselect ?\(([^)]*)\)`)
	selectAll    = regexp.MustCompile(`\b(?:select|all)\b`) // after the column lists are cut out
	systemTarget = regexp.MustCompile(`\blifeholder_system\b`)
)

// SystemColumnsProblems compares, per file of a pack or plugin, the columns its Up section grants
// lifeholder_system beyond id, owner_id and household_id with its system-columns header lines
// (one or several; their union is the declaration). The system role bypasses row-level security,
// so every column it may read is declared where a reviewer sees it. A SELECT on a whole table
// for the system role is a problem as well: grant the columns. The core is not checked (its
// historic files predate the header).
func SystemColumnsProblems(s db.Source) []string {
	if s.Name == db.CoreSourceName {
		return nil
	}
	files, err := readSQLFiles(s.FS)
	if err != nil {
		return []string{fmt.Sprintf("source %s: %v", s.Name, err)}
	}
	var problems []string
	for _, f := range files {
		declared := map[string]bool{}
		for _, h := range f.headers[SystemColumnsHeader] {
			for c := range strings.SplitSeq(h, ",") {
				if c = strings.ToLower(strings.TrimSpace(c)); c != "" {
					declared[c] = true
				}
			}
		}
		granted := map[string]bool{}
		for _, m := range grantStmt.FindAllStringSubmatchIndex(f.up.code, -1) {
			privs, table, to := f.up.code[m[2]:m[3]], tableName(f.up.code[m[4]:m[5]]), f.up.code[m[6]:m[7]]
			if !systemTarget.MatchString(to) {
				continue
			}
			for _, cm := range selectCols.FindAllStringSubmatch(privs, -1) {
				for c := range strings.SplitSeq(cm[1], ",") {
					if c = strings.TrimSpace(c); c != "" && !slices.Contains(fanoutColumns, c) {
						granted[c] = true
					}
				}
			}
			if selectAll.MatchString(selectCols.ReplaceAllString(privs, "")) {
				problems = append(problems, fmt.Sprintf("%s:%d: grants lifeholder_system SELECT on every column of %s; grant (id, owner_id, household_id) and the declared columns only",
					f.name, f.up.lineAt(m[0]), table))
			}
		}
		for _, c := range slices.Sorted(maps.Keys(granted)) {
			if !declared[c] {
				problems = append(problems, fmt.Sprintf("%s: grants lifeholder_system the column %s; declare it in the header: -- +lh %s: %s",
					f.name, c, SystemColumnsHeader, strings.Join(slices.Sorted(maps.Keys(granted)), ", ")))
			}
		}
		for _, c := range slices.Sorted(maps.Keys(declared)) {
			if !granted[c] {
				problems = append(problems, fmt.Sprintf("%s: the %s header declares %s, but no GRANT SELECT (…) TO lifeholder_system in the file gives it", f.name, SystemColumnsHeader, c))
			}
		}
	}
	return problems
}

// CheckSystemColumns fails t for every SystemColumnsProblems problem.
func CheckSystemColumns(t testing.TB, s db.Source) {
	t.Helper()
	for _, p := range SystemColumnsProblems(s) {
		t.Error(p)
	}
}
