package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/migtest"
)

// checkScratchLedger runs the ledger check its tests would (migtest) on a scratch ledger folder.
func checkScratchLedger(t *testing.T, dir string, opts migtest.LedgerOptions) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ledgerFile))
	if err != nil {
		t.Fatal(err)
	}
	migtest.CheckLedger(t, os.DirFS(dir), b, opts)
}

func sqlFiles(t *testing.T, dir string) []string {
	t.Helper()
	_, files, err := readLedgerDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestMigrationNewStartsAndExtendsALedger(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "plugins", "dhl", "migrations")
	l := ledger{Source: "plugin.dhl", Dir: dir}
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.FixedZone("CET", 3600))

	p1, err := newMigration(l, "dhl_parcels", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p1) != "20261228090000_dhl_parcels.sql" {
		t.Errorf("first file %s: want the UTC clock", p1)
	}
	// Same second again: one second above the newest, chained to the line above.
	p2, err := newMigration(l, "dhl_events", "", now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p2) != "20261228090001_dhl_events.sql" {
		t.Errorf("second file %s: want newest+1s", p2)
	}
	// Later on the clock: the clock wins.
	p3, err := newMigration(l, "dhl_more", "", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p3) != "20261228100000_dhl_more.sql" {
		t.Errorf("third file %s: want now", p3)
	}
	text, _ := os.ReadFile(filepath.Join(dir, ledgerFile))
	entries, problems := migtest.ParseLedger(string(text))
	got := []string{}
	for _, e := range entries {
		got = append(got, strings.TrimSpace(e.Version+" "+e.After))
	}
	want := []string{"20261228090000", "20261228090001 20261228090000", "20261228100000 20261228090001"}
	if len(problems) > 0 || !slices.Equal(got, want) {
		t.Errorf("ledger %v %v, want %v", got, problems, want)
	}
	if !strings.HasPrefix(string(text), "# Every merged migration version of plugin.dhl") {
		t.Errorf("a new ledger starts with its header:\n%s", text)
	}
	body, _ := os.ReadFile(p1)
	if !strings.Contains(string(body), "-- +goose Up\n") || !strings.Contains(string(body), "-- +goose Down\n") {
		t.Errorf("template:\n%s", body)
	}
	checkScratchLedger(t, dir, migtest.LedgerOptions{Now: func() time.Time { return now.Add(time.Hour) }})
}

func TestMigrationNewAheadOfTheCalendar(t *testing.T) {
	// The core's versions run ahead of the clock: the next one is newest+1s, not now.
	dir := t.TempDir()
	writeLedger(t, dir, "# core\n20270204210000\n20270204220000 after 20270204210000\n",
		"20270204210000_tax_a.sql", "20270204220000_tax_b.sql")
	l := ledger{Source: "core", Dir: dir}
	p, err := newMigration(l, "finance_c", "", time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "20270204220001_finance_c.sql" {
		t.Errorf("got %s", p)
	}
	// A pinned version (a reserved block) must lie above the newest.
	if _, err := newMigration(l, "finance_d", "20270204220001", time.Now()); err == nil {
		t.Error("a pinned version at the newest was accepted")
	}
	p, err = newMigration(l, "finance_d", "20270205030000", time.Now())
	if err != nil || filepath.Base(p) != "20270205030000_finance_d.sql" {
		t.Errorf("pinned version: %s %v", p, err)
	}
	checkScratchLedger(t, dir, migtest.LedgerOptions{Grandfathered: 1, GrandfatheredLast: "20270204210000", AheadOfCalendar: true})
}

func TestMigrationNewRefuses(t *testing.T) {
	dir := t.TempDir()
	writeLedger(t, dir, "20261201000000\n20261202000000 after 20261201000000\n<<<<<<< HEAD\n",
		"20261201000000_x_a.sql", "20261202000000_x_b.sql")
	l := ledger{Source: "plugin.x", Dir: dir}
	if _, err := newMigration(l, "x_c", "", time.Now()); err == nil || !strings.Contains(err.Error(), "rebase") {
		t.Errorf("a conflicted ledger: %v", err)
	}
	writeLedger(t, dir, "20261201000000\n", "20261201000000_x_a.sql", "20261202000000_x_b.sql")
	if _, err := newMigration(l, "x_c", "", time.Now()); err == nil || !strings.Contains(err.Error(), "missing from versions.txt") {
		t.Errorf("a file missing from the ledger: %v", err)
	}
	for _, name := range []string{"X_c", "c-d", "", "x__c"} {
		if _, err := newMigration(l, name, "", time.Now()); err == nil {
			t.Errorf("name %q accepted", name)
		}
	}
	if len(sqlFiles(t, dir)) != 2 {
		t.Error("a refused call wrote a file")
	}
}

func TestPlanRebase(t *testing.T) {
	target := "# ledger\n20261201000000\n20261202000000 after 20261201000000\n20261203000000 after 20261202000000\n"
	targetFiles := []string{"20261201000000_x_a.sql", "20261202000000_x_b.sql", "20261203000000_x_other.sql"}

	t.Run("after a merge, same version on both sides", func(t *testing.T) {
		// The branch numbered x_mine and x_more after 20261202000000, as main's x_other: git
		// left both sides' lines in a conflict.
		branch := "# ledger\n20261201000000\n20261202000000 after 20261201000000\n<<<<<<< HEAD\n" +
			"20261203000000 after 20261202000000\n20261203000500 after 20261203000000\n=======\n" +
			"20261203000000 after 20261202000000\n>>>>>>> main\n"
		files := append(slices.Clone(targetFiles), "20261203000000_x_mine.sql", "20261203000500_x_more.sql")
		plan, err := planRebase(branch, files, target, targetFiles)
		if err != nil {
			t.Fatal(err)
		}
		wantRenames := [][2]string{{"20261203000000_x_mine.sql", "20261203000001_x_mine.sql"}}
		if !slices.Equal(plan.Renames, wantRenames) {
			t.Errorf("renames %v, want %v (x_more is above already)", plan.Renames, wantRenames)
		}
		want := target + "20261203000001 after 20261203000000\n20261203000500 after 20261203000001\n"
		if plan.Ledger != want || !plan.Changed {
			t.Errorf("ledger:\n%s\nwant:\n%s", plan.Ledger, want)
		}
	})

	t.Run("before the merge", func(t *testing.T) {
		branch := "# ledger\n20261201000000\n20261202000000 after 20261201000000\n20261202100000 after 20261202000000\n"
		files := []string{"20261201000000_x_a.sql", "20261202000000_x_b.sql", "20261202100000_x_mine.sql"}
		plan, err := planRebase(branch, files, target, targetFiles)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(plan.Renames, [][2]string{{"20261202100000_x_mine.sql", "20261203000001_x_mine.sql"}}) {
			t.Errorf("renames %v", plan.Renames)
		}
		if plan.Ledger != target+"20261203000001 after 20261203000000\n" {
			t.Errorf("ledger:\n%s", plan.Ledger)
		}
	})

	t.Run("already above", func(t *testing.T) {
		branch := target + "20261204000000 after 20261203000000\n"
		files := append(slices.Clone(targetFiles), "20261204000000_x_mine.sql")
		plan, err := planRebase(branch, files, target, targetFiles)
		if err != nil || plan.Changed || len(plan.Renames) > 0 {
			t.Errorf("plan %+v %v: want nothing to do", plan, err)
		}
	})

	t.Run("nothing of its own", func(t *testing.T) {
		branch := "# ledger\n20261201000000\n20261202000000 after 20261201000000\n"
		plan, err := planRebase(branch, targetFiles[:2], target, targetFiles)
		if err != nil || plan.Changed {
			t.Errorf("plan %+v %v: want the branch's ledger left alone", plan, err)
		}
	})

	t.Run("a new ledger", func(t *testing.T) {
		branch := "# new\n20261220000000\n"
		plan, err := planRebase(branch, []string{"20261220000000_y_a.sql"}, "", nil)
		if err != nil || plan.Changed {
			t.Errorf("plan %+v %v: the target lacks the ledger, nothing to renumber", plan, err)
		}
	})

	t.Run("a line it cannot place", func(t *testing.T) {
		branch := target + "20261205000000 after 20261203000000\n"
		if _, err := planRebase(branch, append(slices.Clone(targetFiles), "20261206000000_x_mine.sql"), target, targetFiles); err == nil ||
			!strings.Contains(err.Error(), "20261205000000") {
			t.Errorf("a line without a file: %v", err)
		}
		moved := strings.Replace(target, "20261202000000 after 20261201000000", "20261202000000 after 20261201000000 moved pack.de", 1)
		if _, err := planRebase(moved, append(slices.Clone(targetFiles), "20261206000000_x_mine.sql"), target, targetFiles); err == nil {
			t.Error("a line the branch marked moved was dropped silently")
		}
	})

	t.Run("diff3 conflict style", func(t *testing.T) {
		// merge.conflictStyle diff3 adds the merge base's lines between ||||||| and =======;
		// they are neither side's and must not count twice.
		branch := "# ledger\n20261201000000\n<<<<<<< HEAD\n20261202000000 after 20261201000000\n" +
			"20261202100000 after 20261202000000\n||||||| base\n20261202000000 after 20261201000000\n=======\n" +
			"20261202000000 after 20261201000000\n20261203000000 after 20261202000000\n>>>>>>> main\n"
		files := append(slices.Clone(targetFiles), "20261202100000_x_mine.sql")
		plan, err := planRebase(branch, files, target, targetFiles)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Ledger != target+"20261203000001 after 20261203000000\n" {
			t.Errorf("ledger:\n%s", plan.Ledger)
		}
	})

	t.Run("a file the target moved to another ledger", func(t *testing.T) {
		movedTarget := strings.Replace(target, "20261202000000 after 20261201000000", "20261202000000 after 20261201000000 moved pack.de", 1)
		movedFiles := []string{"20261201000000_x_a.sql", "20261203000000_x_other.sql"}
		branch := "# ledger\n20261201000000\n20261202000000 after 20261201000000\n"
		if _, err := planRebase(branch, targetFiles[:2], movedTarget, movedFiles); err == nil || !strings.Contains(err.Error(), "moved pack.de") {
			t.Errorf("a merged file the target moved away was renumbered: %v", err)
		}
	})

	t.Run("two own files of one name", func(t *testing.T) {
		// x_fix at V and V+1 both move up one second: the renames must not collide.
		branch := target + "20261203000000 after 20261202000000\n20261203000001 after 20261203000000\n"
		own := []string{"20261203000000_x_fix.sql", "20261203000001_x_fix.sql"}
		plan, err := planRebase(branch, append(slices.Clone(targetFiles), own...), target, targetFiles)
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		for _, f := range append(slices.Clone(targetFiles), own...) {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(f), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := applyRebase(dir, plan); err != nil {
			t.Fatal(err)
		}
		for name, was := range map[string]string{"20261203000001_x_fix.sql": own[0], "20261203000002_x_fix.sql": own[1]} {
			if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != was {
				t.Errorf("%s holds %q (%v), want the file that was %s", name, b, err, was)
			}
		}
	})

	t.Run("a target out of order", func(t *testing.T) {
		bad := "20261201000000\n20261202000000\n20261203000000 after 20261201000000\n"
		if _, err := planRebase(bad+"20261204000000 after 20261203000000\n", append(slices.Clone(targetFiles), "20261204000000_x_mine.sql"), bad, targetFiles); err == nil {
			t.Error("a broken target ledger passed")
		}
	})
}

// TestMigrationRebaseInAGitRepository runs the whole command on a scratch repository: two
// branches both append to the core ledger and to a plugin's; the merge conflicts on both
// versions.txt; one command renumbers the branch's files and the ledgers pass their check.
func TestMigrationRebaseInAGitRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "lhgen test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "lhgen test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.invalid")
	repo := t.TempDir()
	core := filepath.Join(repo, "migrations")
	plug := filepath.Join(repo, "plugins", "dhl", "migrations")
	sh := func(args ...string) string {
		t.Helper()
		out, err := git(repo, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	newAt := func(l ledger, name, at string) {
		t.Helper()
		now, _ := time.Parse(versionLayout, at)
		if _, err := newMigration(l, name, "", now); err != nil {
			t.Fatal(err)
		}
	}
	sh("init", "-q", "-b", "main")
	writeLedger(t, core, "# core\n20270101000000\n", "20270101000000_platform_a.sql")
	coreL := ledger{Source: "core", Dir: core}
	plugL := ledger{Source: "plugin.dhl", Dir: plug}
	newAt(plugL, "dhl_parcels", "20261201000000")
	sh("add", "-A")
	sh("commit", "-qm", "base")

	sh("checkout", "-qb", "feature")
	newAt(coreL, "tax_mine", "20261228000000")   // 20270101000001
	newAt(plugL, "dhl_events", "20261210000000") // 20261210000000
	newAt(plugL, "dhl_more", "20261210000000")   // 20261210000001
	sh("add", "-A")
	sh("commit", "-qm", "feature")

	sh("checkout", "-q", "main")
	newAt(coreL, "finance_theirs", "20261228000000")
	newAt(plugL, "dhl_theirs", "20261215000000")
	sh("add", "-A")
	sh("commit", "-qm", "main")

	sh("checkout", "-q", "feature")
	if _, err := git(repo, "merge", "-q", "main"); err == nil {
		t.Fatal("the merge did not conflict; the test lost its point")
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"migration", "rebase", "-root", repo, "-onto", "main", "-dry-run"}, &stdout, &stderr); err != nil {
		t.Fatal(err, stderr.String())
	}
	if !strings.Contains(stdout.String(), "tax_mine") || len(sqlFiles(t, core)) != 3 || !slices.Contains(sqlFiles(t, core), "20270101000001_tax_mine.sql") {
		t.Errorf("dry run: %s; files %v", stdout.String(), sqlFiles(t, core))
	}
	stdout.Reset()
	if err := run([]string{"migration", "rebase", "-root", repo, "-onto", "main"}, &stdout, &stderr); err != nil {
		t.Fatal(err, stderr.String())
	}
	t.Log(stdout.String(), stderr.String())

	wantCore := []string{"20270101000000_platform_a.sql", "20270101000001_finance_theirs.sql", "20270101000002_tax_mine.sql"}
	if got := sqlFiles(t, core); !slices.Equal(got, wantCore) {
		t.Errorf("core files %v, want %v", got, wantCore)
	}
	wantPlug := []string{"20261201000000_dhl_parcels.sql", "20261215000000_dhl_theirs.sql", "20261215000001_dhl_events.sql", "20261215000002_dhl_more.sql"}
	if got := sqlFiles(t, plug); !slices.Equal(got, wantPlug) {
		t.Errorf("plugin files %v, want %v", got, wantPlug)
	}
	checkScratchLedger(t, core, migtest.LedgerOptions{Grandfathered: 1, GrandfatheredLast: "20270101000000", AheadOfCalendar: true})
	checkScratchLedger(t, plug, migtest.LedgerOptions{})
	if !strings.Contains(stderr.String(), "git grep") {
		t.Errorf("no hint about code naming the old versions: %s", stderr.String())
	}

	// Done once, nothing left to do: the command is idempotent.
	sh("add", "-A")
	sh("commit", "-qm", "merge main")
	stdout.Reset()
	if err := run([]string{"migration", "rebase", "-root", repo, "-onto", "main"}, &stdout, io.Discard); err != nil || stdout.Len() > 0 {
		t.Errorf("second run: %v %s", err, stdout.String())
	}
	if err := run([]string{"migration", "rebase", "-root", repo, "-onto", "no-such-branch"}, io.Discard, io.Discard); err == nil {
		t.Error("an unknown target passed")
	}
}

// TestMigrationLedgersOfThisRepository: the tools find the real ledgers, and the real ledgers
// pass the check the tools apply before they write.
func TestMigrationLedgersOfThisRepository(t *testing.T) {
	ledgers, err := discoverLedgers("../..", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, l := range ledgers {
		found[l.Source] = filepath.ToSlash(l.Dir)
		text, files, err := readLedgerDir(l.Dir)
		if err != nil {
			t.Fatal(err)
		}
		entries, problems := migtest.ParseLedger(text)
		if p := append(problems, ledgerProblems(entries, files)...); len(p) > 0 {
			t.Errorf("%s: %v", l.Source, p)
		}
		if plan, err := planRebase(text, files, text, files); err != nil || plan.Changed {
			t.Errorf("%s: rebase onto itself: %+v %v", l.Source, plan.Renames, err)
		}
	}
	if found["core"] != "../../migrations" || found["plugin.example"] != "../../plugins/example/migrations" {
		t.Errorf("ledgers %v", found)
	}
	l, err := resolveLedger("../..", "plugin.example", io.Discard)
	if err != nil || filepath.ToSlash(l.Dir) != "../../plugins/example/migrations" {
		t.Errorf("plugin.example: %+v %v", l, err)
	}
	if l, err := resolveLedger("../..", "pack.de", io.Discard); err != nil || filepath.ToSlash(l.Dir) != "../../packs/de/migrations" {
		t.Errorf("pack.de: %+v %v", l, err)
	}
	for _, bad := range []string{"plugin.nosuch", "dhl", "plugin.", "pack.De"} {
		if _, err := resolveLedger("../..", bad, io.Discard); err == nil {
			t.Errorf("source %q resolved", bad)
		}
	}
}

func writeLedger(t *testing.T, dir, text string, files ...string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ledgerFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(migrationTemplate), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
