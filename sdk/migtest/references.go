package migtest

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// AnchorTables are the core tables with a compatibility promise (ADR 0003 §2): never dropped or
// renamed, columns only added. Foreign keys from a pack's or plugin's table may point at these and
// at the source's own tables only; anything else is referenced polymorphically by
// (subject_kind, subject_id), as evidence_links and chunks do.
var AnchorTables = []string{
	"users", "households", "household_persons", "documents", "accounts", "transactions", "emails", "tax_years", "tax_units",
}

// ReferenceOptions parameterise CheckReferences.
type ReferenceOptions struct {
	// HistoricCore exempts the core files up to this version, the ones merged before the ledgers
	// split (ADR 0003 §2); 0 checks every core file.
	HistoricCore int64
	// Anchors replaces AnchorTables (tests).
	Anchors []string
}

// ReferenceProblems checks every file of every source against the Owns lists (ADR 0003 §2-3):
//   - a pack or plugin creates only tables in its Owns, and its Owns names only tables it creates
//     (or adopts with a file); a plugin's new tables carry its id as prefix (dhl_* for plugin.dhl);
//   - none of its tables takes a name of the migration bookkeeping (goose_*_version, river_*),
//     which the runner's grants match by name;
//   - its foreign keys point at its own tables or at anchor tables;
//   - it changes (ALTER TABLE, CREATE INDEX … ON, INSERT, UPDATE, DELETE, TRUNCATE, DROP, triggers,
//     policies, lh_enable_rls, grants, comments) only its own tables;
//   - the core never names a table a pack or plugin owns;
//   - no two sources own one table.
//
// Adopted files are left to AdoptableProblems, historic core files to opts.HistoricCore. The scan
// is textual: dynamic SQL in EXECUTE format(…) is not seen.
func ReferenceProblems(sources []db.Source, opts ReferenceOptions) []string {
	anchors := opts.Anchors
	if anchors == nil {
		anchors = AnchorTables
	}
	var problems []string
	owner := map[string]string{}
	for _, s := range sources {
		for _, t := range s.Owns {
			if prev, ok := owner[t]; ok && prev != s.Name {
				problems = append(problems, fmt.Sprintf("table %s is owned by both %s and %s", t, prev, s.Name))
				continue
			}
			owner[t] = s.Name
		}
	}
	for _, s := range sources {
		files, err := readSQLFiles(s.FS)
		if err != nil {
			problems = append(problems, fmt.Sprintf("source %s: %v", s.Name, err))
			continue
		}
		if s.Name == db.CoreSourceName {
			for _, f := range files {
				if f.version <= opts.HistoricCore {
					continue
				}
				for _, r := range f.refs() {
					if o, ok := owner[r.table]; ok && o != db.CoreSourceName {
						problems = append(problems, fmt.Sprintf("%s:%d: the core %s %s, a table of %s; the core never depends on a pack or plugin (ADR 0003 §2)",
							f.name, r.line, r.kind, r.table, o))
					}
				}
			}
			continue
		}
		problems = append(problems, sourceReferenceProblems(s, files, anchors)...)
	}
	return problems
}

// sourceReferenceProblems are ReferenceProblems' rules for one pack or plugin.
func sourceReferenceProblems(s db.Source, files []sqlFile, anchors []string) []string {
	var problems []string
	created := map[string]bool{}
	prefix := pluginTablePrefix(s.Name)
	for _, f := range files {
		adopted := slices.Contains(s.Adopt, f.version)
		for _, r := range f.refs() {
			if r.kind == refCreate {
				created[r.table] = true
			}
			if adopted {
				continue
			}
			if p := refProblem(s, r, anchors); p != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: %s", f.name, r.line, p))
			}
			if r.kind == refCreate && prefix != "" && !strings.HasPrefix(r.table, prefix) {
				problems = append(problems, fmt.Sprintf("%s:%d: %s creates %s; a plugin's tables carry its id as prefix (%s*)", f.name, r.line, s.Name, r.table, prefix))
			}
			if r.kind == refCreate && bookkeepingName(r.table) {
				problems = append(problems, fmt.Sprintf("%s:%d: %s creates %s, a name of the migration bookkeeping (goose_*_version, river_*): "+
					"the owner's bookkeeping grants give lifeholder_app and the BYPASSRLS lifeholder_system access to such tables by name",
					f.name, r.line, s.Name, r.table))
			}
		}
	}
	for _, t := range s.Owns {
		if !created[t] {
			problems = append(problems, fmt.Sprintf("source %s: Owns lists %s, but none of its files creates it", s.Name, t))
		}
	}
	return problems
}

// refProblem judges one table reference of a pack or plugin file; "" when it is fine.
func refProblem(s db.Source, r tableRef, anchors []string) string {
	own := slices.Contains(s.Owns, r.table)
	switch {
	case own:
		return ""
	case r.kind == refCreate:
		return fmt.Sprintf("%s creates %s, which is not in its Owns", s.Name, r.table)
	case r.kind == refReferences && slices.Contains(anchors, r.table):
		return ""
	case r.kind == refReferences:
		return fmt.Sprintf("%s references %s: foreign keys across sources point only at anchor tables (%s); reference anything else by (subject_kind, subject_id)",
			s.Name, r.table, strings.Join(anchors, ", "))
	default:
		return fmt.Sprintf("%s %s %s, a table it does not own; a source writes and alters only its own tables", s.Name, r.kind, r.table)
	}
}

// bookkeepingName reports a table name the migration runner treats as bookkeeping
// (sdk/db grantsSQL): a ledger table (db.IsLedgerTable), which app and system may
// read, or a River table, on which the system role holds INSERT, UPDATE and DELETE. A pack or
// plugin table with such a name would get those grants at every start, past its own policies and
// the system role's column grants, so no unit may create one.
func bookkeepingName(table string) bool {
	return db.IsLedgerTable(table) || strings.HasPrefix(table, "river_")
}

// pluginTablePrefix is the table prefix a plugin's new tables carry ("plugin.equate-plus" →
// "equate_plus_"); "" for packs, whose tables carry their own id or a module's name (ADR 0003 §3).
func pluginTablePrefix(name string) string {
	id, ok := strings.CutPrefix(name, "plugin.")
	if !ok {
		return ""
	}
	return strings.ReplaceAll(id, "-", "_") + "_"
}

// refs are the table references of both sections: a Down section that alters another source's
// table is as wrong as an Up one.
func (f sqlFile) refs() []tableRef { return append(f.up.tableRefs(), f.down.tableRefs()...) }

// CheckReferences fails t for every ReferenceProblems problem.
func CheckReferences(t testing.TB, sources []db.Source, opts ReferenceOptions) {
	t.Helper()
	for _, p := range ReferenceProblems(sources, opts) {
		t.Error(p)
	}
}

// AdoptableProblems checks that every version a source adopts may be adopted (ADR 0003 §4): the
// file is in the source and no longer in core, and it is self-contained, creating and changing
// only tables in the source's Owns and pointing foreign keys only at those and at anchor tables.
func AdoptableProblems(s db.Source, core fs.FS, anchors []string) []string {
	if anchors == nil {
		anchors = AnchorTables
	}
	var problems []string
	files, err := readSQLFiles(s.FS)
	if err != nil {
		return []string{fmt.Sprintf("source %s: %v", s.Name, err)}
	}
	coreVersions, err := db.Versions(core)
	if err != nil {
		return []string{fmt.Sprintf("core: %v", err)}
	}
	for _, v := range s.Adopt {
		i := slices.IndexFunc(files, func(f sqlFile) bool { return f.version == v })
		if i < 0 {
			problems = append(problems, fmt.Sprintf("source %s adopts %d but has no file with that version", s.Name, v))
			continue
		}
		f := files[i]
		if c := coreVersions[v]; c != "" {
			problems = append(problems, fmt.Sprintf("source %s adopts %s, but the core still has %s: move the file, do not copy it", s.Name, f.name, c))
		}
		for _, r := range f.refs() {
			if p := refProblem(s, r, anchors); p != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: not self-contained, cannot be adopted: %s", f.name, r.line, p))
			}
		}
	}
	return problems
}

// CheckAdoptable fails t for every AdoptableProblems problem, with the default anchors.
func CheckAdoptable(t testing.TB, s db.Source, core fs.FS) {
	t.Helper()
	for _, p := range AdoptableProblems(s, core, nil) {
		t.Error(p)
	}
}
