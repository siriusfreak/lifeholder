// Package migrations embeds the core ledger's goose SQL files, so the binary migrates itself at
// startup (db.Migrate) and tests clone a template migrated from exactly the same files. Packs and
// plugins carry ledgers of their own (ADR 0003); this one keeps goose_db_version and every
// historic file.
package migrations

import (
	"embed"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// FS holds every *.sql file in this directory at its root, as goose expects.
//
//go:embed *.sql
var FS embed.FS

// Core is the core ledger over FS: the first source of every migration run.
func Core() db.Source { return db.CoreSource(FS) }

// The core ledger is compiled into every binary that links this package: the test kits of the SDK
// (dbtest) migrate a test database with it without importing this package (roadmap F10b).
func init() { db.RegisterCore(FS) }
