package identity

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/migrations"
)

// contractFrom is the first migration of the contract release (T10, ADR 0011 §1). The upgrade tests
// of earlier expands migrate up to the release before it: the schema whose start fills what the
// contract then requires (a household's country and zone, its persons, the tax units).
const contractFrom = "20270204230000"

// isContract reports a migration file of the contract release or later.
func isContract(name string) bool {
	v, _, _ := strings.Cut(name, "_")
	return strings.HasSuffix(name, ".sql") && v >= contractFrom
}

// preContract is the core ledger without the contract release's files.
func preContract(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if isContract(n) {
			continue
		}
		b, err := fs.ReadFile(migrations.FS, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}
