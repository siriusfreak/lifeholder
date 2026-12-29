package archtest

import (
	"io/fs"
	"os"
	"testing"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/migtest"
)

// Production applied migrations in the order they were merged, and goose runs with out-of-order
// allowed, so a file whose version sorts below an applied one still runs there, last. A fresh
// database (tests, a restore) runs the same file in version order, before the newer ones: the two
// schemas can differ. Up to 20270203010000 versions were not wall-clock timestamps and landed out
// of order; those are all on production and stay as they are. From here on every new version
// goes above the newest merged one, recorded in migrations/versions.txt (migtest.LedgerProblems
// explains the "V after P" lines). Packs and plugins keep ledgers of their own (ADR 0003) and run
// the same check with no grandfathered part.

// grandfathered pins the versions merged before the ledger existed: the ledger's first
// grandfatheredCount entries end with grandfatheredLast. An entry inserted among them (a new file
// numbered below production's newest) shifts that line and fails.
const (
	grandfatheredCount = 122
	grandfatheredLast  = "20270203010000"
)

// historicCore is the newest core migration from before the ledgers split (ADR 0003 §2): the
// core files up to it are exempt from the reference rules, which no historic file was written to.
const historicCore = 20270203230000

// coreLedger is how the core's versions.txt is checked: its grandfathered part, and versions
// that run ahead of the calendar.
var coreLedger = migtest.LedgerOptions{
	Grandfathered:     grandfatheredCount,
	GrandfatheredLast: grandfatheredLast,
	AheadOfCalendar:   true,
}

// TestMigrationVersions enforces the version rule (migrations/README.md) on the real files.
func TestMigrationVersions(t *testing.T) {
	files, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < grandfatheredCount {
		t.Fatalf("found only %d migrations", len(files))
	}
	b, err := os.ReadFile("../../migrations/versions.txt")
	if err != nil {
		t.Fatal(err)
	}
	migtest.CheckLedger(t, migrations.FS, b, coreLedger)
}

// TestMigrationStatements holds the core to the statement rules that apply to it: a backfill that
// lifts FORCE ROW LEVEL SECURITY restores it in the same section (ADR 0011 §2). The rules only
// for packs and plugins (no SECURITY DEFINER, no DISABLE ROW LEVEL SECURITY, ...) do not apply:
// the core defines the helpers they would bypass.
func TestMigrationStatements(t *testing.T) {
	migtest.CheckStatements(t, migrations.Core())
}

// TestMigrationReferences: the core never names a table of a pack or plugin (ADR 0003 §2). With
// the core as the only compiled-in source this holds trivially; the units' sources join the list
// when they get ledgers of their own.
func TestMigrationReferences(t *testing.T) {
	migtest.CheckReferences(t, []db.Source{migrations.Core()}, migtest.ReferenceOptions{HistoricCore: historicCore})
}
