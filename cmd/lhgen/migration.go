package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/migtest"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// migration registers `lhgen migration` (M2, ADR 0003 §6): the ledger tooling.
//
//	lhgen migration new [-root DIR] [-dir DIR] [-version V] SOURCE NAME
//	lhgen migration rebase [-root DIR] [-onto REF] [-dry-run] [SOURCE|DIR...]
//
// new adds the file <version>_<NAME>.sql to SOURCE's ledger (core, pack.<id> or plugin.<id>) and
// appends "<version> after <last line>" to its versions.txt; the version is max(now, newest+1s)
// in UTC. rebase renumbers a branch's unmerged files above the newest version of the target branch
// and rewrites their ledger lines, so the deliberate "two branches append, one fails" conflict of a
// versions.txt is fixed by one command.
func init() {
	commands["migration"] = command{
		usage: "migration new [-root DIR] [-dir DIR] [-version V] SOURCE NAME | migration rebase [-root DIR] [-onto REF] [-dry-run] [SOURCE|DIR...]  add a migration to a ledger, or renumber a branch's migrations above the target's",
		run:   runMigration,
	}
}

func runMigration(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("migration: want new or rebase")
	}
	switch args[0] {
	case "new":
		return runMigrationNew(args[1:], stdout, stderr)
	case "rebase":
		return runMigrationRebase(args[1:], stdout, stderr)
	}
	return fmt.Errorf("migration: unknown subcommand %q; want new or rebase", args[0])
}

// versionLayout is the layout of a migration version: a UTC timestamp to the second.
const versionLayout = "20060102150405"

// ledgerFile is the merge-order ledger in a source's migration folder.
const ledgerFile = "versions.txt"

var (
	// migrationNamePart is the part of a file name after the version: <module>_<what>, as
	// migtest's file-name rule wants it.
	migrationNamePart = regexp.MustCompile(`^[a-z0-9]+(?:_[a-z0-9]+)*$`)
	// migrationFile splits a migration file name into its version and the rest.
	migrationFile = regexp.MustCompile(`^(\d{14})_([a-z0-9]+(?:_[a-z0-9]+)*)\.sql$`)
	// conflictMarker is a line git leaves in a file with a merge conflict.
	conflictMarker = regexp.MustCompile(`^(<{7}|={7}|>{7}|\|{7})(\s|$)`)
)

// ledger is one source's migration folder: the *.sql files at its root and its versions.txt.
type ledger struct {
	Source string // core, pack.<id>, plugin.<id>
	Dir    string
}

// resolveLedger finds the folder of a source in the repository at root: the core's migrations/,
// a pack's or plugin's folder named by the migrations field of its manifest (migrations/ when the
// field is empty).
func resolveLedger(root, source string, stderr io.Writer) (ledger, error) {
	if source == db.CoreSourceName {
		return ledger{Source: source, Dir: filepath.Join(root, "migrations")}, nil
	}
	if _, err := db.LedgerTable(source); err != nil {
		return ledger{}, err
	}
	kind, id, _ := strings.Cut(source, ".")
	unit := filepath.Join(root, kind+"s", id)
	if _, err := os.Stat(unit); err != nil {
		return ledger{}, fmt.Errorf("%s: no unit folder %s (name the ledger folder with -dir)", source, unit)
	}
	return ledger{Source: source, Dir: filepath.Join(unit, unitMigrationsDir(unit, stderr))}, nil
}

// unitMigrationsDir is the migrations field of the unit's manifest, or "migrations".
func unitMigrationsDir(unit string, stderr io.Writer) string {
	b, err := os.ReadFile(filepath.Join(unit, plugin.FileName))
	if err != nil {
		return "migrations"
	}
	m, err := plugin.Parse(b)
	if err != nil {
		fmt.Fprintf(stderr, "lhgen: %s: %v; assuming migrations/\n", unit, err)
		return "migrations"
	}
	if m.Migrations == "" {
		return "migrations"
	}
	return filepath.Clean(filepath.FromSlash(m.Migrations))
}

// discoverLedgers lists every ledger of the repository at root: the core and each pack's and
// plugin's migration folder that has a versions.txt or a migration.
func discoverLedgers(root string, stderr io.Writer) ([]ledger, error) {
	var ledgers []ledger
	if st, err := os.Stat(filepath.Join(root, "migrations")); err == nil && st.IsDir() {
		ledgers = append(ledgers, ledger{Source: db.CoreSourceName, Dir: filepath.Join(root, "migrations")})
	}
	for _, kind := range []string{"pack", "plugin"} {
		units, err := os.ReadDir(filepath.Join(root, kind+"s"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, u := range units {
			if !u.IsDir() {
				continue
			}
			unit := filepath.Join(root, kind+"s", u.Name())
			dir := filepath.Join(unit, unitMigrationsDir(unit, stderr))
			if _, err := os.Stat(filepath.Join(dir, ledgerFile)); err == nil {
				ledgers = append(ledgers, ledger{Source: kind + "." + u.Name(), Dir: dir})
				continue
			}
			if sql, _ := filepath.Glob(filepath.Join(dir, "*.sql")); len(sql) > 0 {
				ledgers = append(ledgers, ledger{Source: kind + "." + u.Name(), Dir: dir})
			}
		}
	}
	return ledgers, nil
}

// readLedgerDir reads a ledger folder: the text of its versions.txt ("" when there is none) and
// the names of the *.sql files at its root.
func readLedgerDir(dir string) (text string, files []string, err error) {
	b, err := os.ReadFile(filepath.Join(dir, ledgerFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, err
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return "", nil, err
	}
	for _, p := range paths {
		files = append(files, filepath.Base(p))
	}
	return string(b), files, nil
}

// ledgerProblems checks a ledger the way its tests do (migtest.LedgerProblems), with the options
// read from the ledger itself: the leading lines without "after" are its grandfathered part (the
// core's 122, a new ledger's first line). The clock is not checked: the core runs ahead of it, and
// the tools never number into the future beyond max(now, newest+1s).
func ledgerProblems(entries []migtest.LedgerEntry, files []string) []string {
	opts := migtest.LedgerOptions{AheadOfCalendar: true}
	for _, e := range entries {
		if e.After != "" {
			break
		}
		opts.Grandfathered++
		opts.GrandfatheredLast = e.Version
	}
	return migtest.LedgerProblems(files, entries, opts)
}

// newestVersion is the highest version of the entries and the files ("" when there is none).
func newestVersion(entries []migtest.LedgerEntry, files []string) string {
	newest := ""
	for _, e := range entries {
		newest = max(newest, e.Version)
	}
	for _, f := range files {
		if m := migrationFile.FindStringSubmatch(f); m != nil {
			newest = max(newest, m[1])
		}
	}
	return newest
}

// nextVersion is the first version above v (one second later).
func nextVersion(v string) (string, error) {
	t, err := time.Parse(versionLayout, v)
	if err != nil {
		return "", fmt.Errorf("version %s is not a timestamp: %w", v, err)
	}
	return t.Add(time.Second).Format(versionLayout), nil
}

// ledgerLine is the versions.txt line of version v appended after the line of prev.
func ledgerLine(v, prev string) string {
	if prev == "" {
		return v
	}
	return v + " after " + prev
}

// lastEntry is the version of the ledger's last line ("" when it has none).
func lastEntry(entries []migtest.LedgerEntry) string {
	if len(entries) == 0 {
		return ""
	}
	return entries[len(entries)-1].Version
}

// appendLines appends lines to a versions.txt text, keeping it newline-terminated.
func appendLines(text string, lines ...string) string {
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text + strings.Join(lines, "\n") + "\n"
}

// newLedgerHeader starts the versions.txt of a ledger that has none yet.
func newLedgerHeader(source string) string {
	return fmt.Sprintf(`# Every merged migration version of %s, in merge order, strictly increasing (ADR 0003 §6;
# migtest.CheckLedger checks it). The first line is a version alone, every later one
# "<version> after <the line above>", numbered by the UTC clock. "lhgen migration new" appends a
# line; when another branch appended first, "lhgen migration rebase" renumbers this branch's files.
`, source)
}

// migrationTemplate is the body of a new migration file.
const migrationTemplate = `-- TODO: what this migration changes and why; whether it is an expand, backfill, rewrite or
-- contract migration (ADR 0011).
-- +goose Up

-- +goose Down
`

// newMigration adds the migration NAME to the ledger l: the file and its versions.txt line. version
// pins the version ("" picks max(now, newest+1s)). It returns the new file's path.
func newMigration(l ledger, name, version string, now time.Time) (string, error) {
	if !migrationNamePart.MatchString(name) {
		return "", fmt.Errorf("name %q: want <module>_<what> in lower case (a-z, 0-9, words joined by _)", name)
	}
	text, files, err := readLedgerDir(l.Dir)
	if err != nil {
		return "", err
	}
	entries, problems := migtest.ParseLedger(text)
	problems = append(problems, ledgerProblems(entries, files)...)
	if len(problems) > 0 {
		return "", fmt.Errorf("%s: %s is not in order, fix it first (after a merge brought in another branch's line: lhgen migration rebase):\n  %s",
			l.Source, filepath.Join(l.Dir, ledgerFile), strings.Join(problems, "\n  "))
	}
	newest := newestVersion(entries, files)
	if version == "" {
		version = now.UTC().Format(versionLayout)
		if newest != "" {
			next, err := nextVersion(newest)
			if err != nil {
				return "", err
			}
			version = max(version, next)
		}
	} else {
		if _, err := time.Parse(versionLayout, version); err != nil || len(version) != len(versionLayout) {
			return "", fmt.Errorf("version %q is not YYYYMMDDHHMMSS", version)
		}
		if version <= newest {
			return "", fmt.Errorf("version %s is not above %s, the newest of %s", version, newest, l.Source)
		}
	}
	if err := os.MkdirAll(l.Dir, 0o755); err != nil {
		return "", err
	}
	if text == "" {
		text = newLedgerHeader(l.Source)
	}
	path := filepath.Join(l.Dir, version+"_"+name+".sql")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(migrationTemplate); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(l.Dir, ledgerFile), []byte(appendLines(text, ledgerLine(version, lastEntry(entries)))), 0o644); err != nil {
		return "", errors.Join(err, os.Remove(path))
	}
	return path, nil
}

func runMigrationNew(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("migration new", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "the repository's root")
	dir := fs.String("dir", "", "the ledger folder (default: the source's folder under -root)")
	version := fs.String("version", "", "the version, YYYYMMDDHHMMSS, above the ledger's newest (default: max(now, newest+1s) in UTC)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("migration new: want SOURCE NAME, e.g. lhgen migration new plugin.dhl dhl_parcels")
	}
	source, name := fs.Arg(0), fs.Arg(1)
	var l ledger
	if *dir != "" {
		if _, err := db.LedgerTable(source); err != nil && source != db.CoreSourceName {
			return err
		}
		l = ledger{Source: source, Dir: *dir}
	} else {
		var err error
		if l, err = resolveLedger(*root, source, stderr); err != nil {
			return err
		}
	}
	path, err := newMigration(l, strings.TrimSuffix(name, ".sql"), *version, time.Now())
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s\n", path)
	if source != db.CoreSourceName && !strings.HasPrefix(name, strings.SplitN(source, ".", 2)[1]) {
		fmt.Fprintf(stderr, "lhgen: note: tables of %s carry its id as prefix (ADR 0003 §3)\n", source)
	}
	return nil
}

// rebasePlan is what rebase does to one ledger: the files it renames (old name → new name) and
// the new text of its versions.txt.
type rebasePlan struct {
	Renames [][2]string
	Ledger  string
	// Changed is false when the ledger already sits above the target: nothing to write.
	Changed bool
}

// stripConflictMarkers drops the lines git writes around a conflict, so a versions.txt left
// conflicted by a merge or rebase reads as both sides' lines. The merge base's lines between
// "|||||||" and "=======" (merge.conflictStyle diff3 or zdiff3) are dropped too: they are neither
// side's.
func stripConflictMarkers(text string) string {
	var b strings.Builder
	inBase := false
	for line := range strings.Lines(text) {
		if m := conflictMarker.FindStringSubmatch(line); m != nil {
			inBase = m[1] == "|||||||"
			continue
		}
		if inBase {
			continue
		}
		b.WriteString(line)
	}
	return b.String()
}

// planRebase renumbers a branch's own migrations of one ledger above the target's. branchText
// and branchFiles are the branch's versions.txt (conflict markers allowed) and *.sql files;
// targetText and targetFiles the same on the target branch.
//
// The branch's own files are those the target does not have (by name). They keep their order
// and their version when it is already above the target's newest and the previous own file;
// otherwise they get the next second above. The new versions.txt is the target's, followed by
// one "V after P" line per own file. Every other line of the branch must be a line of the target
// (same version, same "moved"), or the plan fails: rebase never drops a line it cannot place.
func planRebase(branchText string, branchFiles []string, targetText string, targetFiles []string) (rebasePlan, error) {
	targetEntries, problems := migtest.ParseLedger(targetText)
	if len(problems) > 0 {
		return rebasePlan{}, fmt.Errorf("the target's versions.txt: %s", strings.Join(problems, "; "))
	}
	branchEntries, problems := migtest.ParseLedger(stripConflictMarkers(branchText))
	if len(problems) > 0 {
		return rebasePlan{}, fmt.Errorf("versions.txt: %s", strings.Join(problems, "; "))
	}
	inTarget := map[string]bool{}
	for _, f := range targetFiles {
		inTarget[f] = true
	}
	type ownFile struct{ name, version, rest string }
	var own []ownFile
	ownVersion := map[string]bool{}
	for _, f := range branchFiles {
		if inTarget[f] {
			continue
		}
		m := migrationFile.FindStringSubmatch(f)
		if m == nil {
			return rebasePlan{}, fmt.Errorf("%s: name is not YYYYMMDDHHMMSS_<module>_<what>.sql", f)
		}
		own = append(own, ownFile{f, m[1], m[2]})
		ownVersion[m[1]] = true
	}
	slices.SortFunc(own, func(a, b ownFile) int { return strings.Compare(a.version+a.rest, b.version+b.rest) })
	if len(own) == 0 && stripConflictMarkers(branchText) == branchText {
		// Nothing of this branch's own: the ledger stays as the branch has it (a merge brings the
		// target's lines with the target's files).
		return rebasePlan{Ledger: branchText}, nil
	}

	targetLine := map[string]string{}
	for _, e := range targetEntries {
		targetLine[e.Version] = e.Moved
	}
	for _, f := range own {
		if moved := targetLine[f.version]; moved != "" {
			// The target moved this merged file to another ledger (ADR 0003 §4): it is history,
			// not this branch's, and must keep its version.
			return rebasePlan{}, fmt.Errorf("%s: the target marks %s moved %s; merge it first, a merged file is never renumbered", f.name, f.version, moved)
		}
	}
	var stray []string
	for _, e := range branchEntries {
		if ownVersion[e.Version] {
			continue
		}
		if moved, ok := targetLine[e.Version]; !ok || moved != e.Moved {
			stray = append(stray, fmt.Sprintf("line %d (%s)", e.Line, strings.TrimSpace(ledgerLine(e.Version, e.After)+" moved "+e.Moved)))
		}
	}
	if len(stray) > 0 {
		return rebasePlan{}, fmt.Errorf("versions.txt has lines that are neither the target's nor of a file only this branch has: %s; fix them by hand", strings.Join(stray, ", "))
	}

	base := targetText
	if base == "" {
		// The target has no versions.txt here (the branch starts this ledger): keep the branch's
		// leading comments.
		for line := range strings.Lines(branchText) {
			if !strings.HasPrefix(line, "#") {
				break
			}
			base += line
		}
	}
	plan := rebasePlan{Ledger: base}
	next := ""
	if newest := newestVersion(targetEntries, targetFiles); newest != "" {
		var err error
		if next, err = nextVersion(newest); err != nil {
			return rebasePlan{}, err
		}
	}
	prev := lastEntry(targetEntries)
	var lines []string
	for _, f := range own {
		v := f.version
		if v < next {
			v = next
		}
		if v != f.version {
			plan.Renames = append(plan.Renames, [2]string{f.name, v + "_" + f.rest + ".sql"})
		}
		lines = append(lines, ledgerLine(v, prev))
		prev = v
		var err error
		if next, err = nextVersion(v); err != nil {
			return rebasePlan{}, err
		}
	}
	if len(lines) > 0 {
		plan.Ledger = appendLines(base, lines...)
	}
	plan.Changed = plan.Ledger != branchText || len(plan.Renames) > 0

	// The result must pass the ledger check against the files it leaves (the target's and the
	// branch's own, renamed).
	renamed := map[string]string{}
	for _, r := range plan.Renames {
		renamed[r[0]] = r[1]
	}
	files := slices.Clone(targetFiles)
	for _, f := range own {
		files = append(files, cmp.Or(renamed[f.name], f.name))
	}
	entries, problems := migtest.ParseLedger(plan.Ledger)
	if problems = append(problems, ledgerProblems(entries, files)...); len(problems) > 0 {
		return rebasePlan{}, fmt.Errorf("the rebased ledger would not pass its check (is the target's in order?):\n  %s", strings.Join(problems, "\n  "))
	}
	return plan, nil
}

// applyRebase renames the files of a plan in dir and writes its versions.txt. Versions only move
// up and the own files keep their order, so renaming from the newest down never lands on a name
// another own file still holds (x_fix at V and V+1 both move up one second); a name taken by
// anything else is refused before the first rename.
func applyRebase(dir string, plan rebasePlan) error {
	from := map[string]bool{}
	for _, r := range plan.Renames {
		from[r[0]] = true
	}
	for _, r := range plan.Renames {
		to := filepath.Join(dir, r[1])
		if _, err := os.Stat(to); err == nil && !from[r[1]] {
			return fmt.Errorf("%s exists already", to)
		}
	}
	for _, r := range slices.Backward(plan.Renames) {
		if err := os.Rename(filepath.Join(dir, r[0]), filepath.Join(dir, r[1])); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(dir, ledgerFile), []byte(plan.Ledger), 0o644)
}

func runMigrationRebase(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("migration rebase", flag.ContinueOnError)
	fs.SetOutput(stderr)
	root := fs.String("root", ".", "the repository's root")
	onto := fs.String("onto", "main", "the target branch (any git revision)")
	dryRun := fs.Bool("dry-run", false, "print what would change, write nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var ledgers []ledger
	if fs.NArg() == 0 {
		var err error
		if ledgers, err = discoverLedgers(*root, stderr); err != nil {
			return err
		}
	}
	for _, a := range fs.Args() {
		if st, err := os.Stat(a); err == nil && st.IsDir() {
			ledgers = append(ledgers, ledger{Source: a, Dir: a})
			continue
		}
		l, err := resolveLedger(*root, a, stderr)
		if err != nil {
			return err
		}
		ledgers = append(ledgers, l)
	}
	if err := gitRun(*root, "rev-parse", "--verify", "--quiet", *onto+"^{commit}"); err != nil {
		return fmt.Errorf("rebase: %s is no commit of the repository at %s", *onto, *root)
	}
	var renamed []string
	for _, l := range ledgers {
		branchText, branchFiles, err := readLedgerDir(l.Dir)
		if err != nil {
			return err
		}
		targetText, targetFiles, err := targetLedger(l.Dir, *onto)
		if err != nil {
			return fmt.Errorf("%s: %w", l.Source, err)
		}
		plan, err := planRebase(branchText, branchFiles, targetText, targetFiles)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", l.Source, l.Dir, err)
		}
		if !plan.Changed {
			continue
		}
		if missing := slices.DeleteFunc(slices.Clone(targetFiles), func(f string) bool { return slices.Contains(branchFiles, f) }); len(missing) > 0 {
			fmt.Fprintf(stderr, "lhgen: %s: %s has %d files this tree lacks (%s, ...): merge or rebase onto it and keep this versions.txt\n",
				l.Source, *onto, len(missing), missing[0])
		}
		for _, r := range plan.Renames {
			fmt.Fprintf(stdout, "%s: %s -> %s\n", l.Source, filepath.Join(l.Dir, r[0]), r[1])
			renamed = append(renamed, r[0][:len(versionLayout)])
		}
		fmt.Fprintf(stdout, "%s: %s rewritten above %s\n", l.Source, filepath.Join(l.Dir, ledgerFile), *onto)
		if *dryRun {
			continue
		}
		if err := applyRebase(l.Dir, plan); err != nil {
			return fmt.Errorf("%s: %w", l.Source, err)
		}
	}
	if len(renamed) > 0 {
		fmt.Fprintf(stderr, "lhgen: renumbered %s: code that names a version (Source.Adopt, RequiresCore, tests) needs the new one: git grep -n -e %s\n",
			strings.Join(renamed, ", "), strings.Join(renamed, " -e "))
	}
	return nil
}
