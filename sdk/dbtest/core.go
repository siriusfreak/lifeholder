package dbtest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// The core's schema (roadmap F10b): the SDK imports nothing of the core, so the core ledger
// reaches the template as a source found at run time, the first of:
//
//  1. the ledger compiled into the test binary: the core's package lifeholder/migrations
//     registers itself (db.RegisterCore) in every binary that links it (the composition root's
//     tests, the core's modules that import it, a distribution's tests that blank-import it);
//  2. EnvCoreLedger, a folder of the core ledger's files: an outside plugin that requires only
//     lifeholder/sdk points it at a checkout's migrations/ (plugins/example/ci/outside.sh);
//  3. the migrations/ folder of the checkout the test runs in: the nearest parent of the working
//     directory (a package's folder under go test) that holds migrations/versions.txt and
//     sdk/go.mod, so a test of this repository (an in-repo plugin's, the SDK's own) finds the
//     files it was written against.
//
// Without any of them a test that needs the database fails and says how to provide one.

// EnvCoreLedger names a folder of the core ledger's goose files (the core's migrations/).
const EnvCoreLedger = "LIFEHOLDER_TEST_CORE_LEDGER"

var core struct {
	once sync.Once
	src  db.Source
	err  error
}

// CoreLedger is the core ledger the template is migrated with (see above), or why there is none.
func CoreLedger() (db.Source, error) {
	core.once.Do(func() { core.src, core.err = findCore() })
	return core.src, core.err
}

// CoreFS is the core ledger's files, for a test that reads them (the order of the core's
// migrations, one migration's SQL); it fails the test when there is no core ledger.
func CoreFS(t testing.TB) fs.FS {
	t.Helper()
	src, err := CoreLedger()
	if err != nil {
		t.Fatal(err)
	}
	return src.FS
}

// CoreSource is CoreLedger as a source, failing the test when there is none.
func CoreSource(t testing.TB) db.Source {
	t.Helper()
	src, err := CoreLedger()
	if err != nil {
		t.Fatal(err)
	}
	return src
}

var errNoCore = errors.New("dbtest: no core ledger: link lifeholder/migrations (a blank import in a test file), " +
	"set " + EnvCoreLedger + " to the core's migrations folder, or run inside a checkout of the core")

func findCore() (db.Source, error) {
	if src, ok := db.RegisteredCore(); ok {
		return src, nil
	}
	if dir := os.Getenv(EnvCoreLedger); dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "versions.txt")); err != nil {
			return db.Source{}, fmt.Errorf("dbtest: %s=%s is not the core's migrations folder: %w", EnvCoreLedger, dir, err)
		}
		return db.CoreSource(os.DirFS(dir)), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return db.Source{}, fmt.Errorf("%w (%v)", errNoCore, err)
	}
	for dir := wd; ; dir = filepath.Dir(dir) {
		if isFile(filepath.Join(dir, "migrations", "versions.txt")) && isFile(filepath.Join(dir, "sdk", "go.mod")) {
			return db.CoreSource(os.DirFS(filepath.Join(dir, "migrations"))), nil
		}
		if filepath.Dir(dir) == dir {
			return db.Source{}, errNoCore
		}
	}
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
