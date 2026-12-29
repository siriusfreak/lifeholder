package db_test

import (
	"io/fs"
	"testing"
)

// preContract is the core ledger without the contract release's files (T10, from 20270204230000
// on). The upgrade tests of earlier releases end there: the contract needs what the previous
// release's start fills (a household's country and zone, persons, tax units), which these tests'
// hand-made households do not have.
func preContract(t *testing.T) fs.FS {
	t.Helper()
	return prodAt(t, "20270204229999")
}
