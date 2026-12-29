package actions_test

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// preContract is the core ledger without the contract release's files (T10, from 20270204230000
// on): the schema the previous release ran on.
func preContract(t *testing.T) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	core := dbtest.CoreFS(t)
	names, err := fs.Glob(core, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if v, _, _ := strings.Cut(n, "_"); v >= "20270204230000" {
			continue
		}
		b, err := fs.ReadFile(core, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}
