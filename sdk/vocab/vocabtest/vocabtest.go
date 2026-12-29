// Package vocabtest holds the checks a module that owns open value sets runs in its tests (ADR 0002
// §3): the database's CHECK of every column is the set's shape, and the module's declarations build
// a registry.
//
// Stability: experimental
package vocabtest

import (
	"context"
	"fmt"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Registry builds the registry of the owning module's declarations and the extra units' (a plugin
// or pack adding keys), failing the test on an invalid one.
func Registry(t testing.TB, owner vocab.Declared, extra ...vocab.Declared) *vocab.Registry {
	t.Helper()
	r, err := vocab.New(nil, append([]vocab.Declared{owner}, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Owner is the declaration of a module that implements both provider interfaces.
func Owner(unit string, m interface {
	vocab.SetsProvider
	vocab.Provider
}) vocab.Declared {
	return vocab.Declared{Unit: unit, Sets: m.VocabularySets(), Entries: m.Vocabulary()}
}

// CheckShapes compares the CHECK of every scalar column of sets in the migrated database d with the
// set's shape: <table>_<column>_check must be exactly "<column> ~ '<shape>'", so the database
// accepts every key the registry can hold. Array columns have a check of their own and are skipped.
func CheckShapes(t testing.TB, d *dbtest.DB, sets []vocab.Set) {
	t.Helper()
	for _, s := range sets {
		for _, c := range s.Columns {
			if c.Array {
				continue
			}
			var def string
			err := d.AppPool().QueryRow(context.Background(), `SELECT pg_get_constraintdef(oid) FROM pg_constraint
				WHERE conrelid = $1::regclass AND conname = $2`, c.Table, c.Table+"_"+c.Column+"_check").Scan(&def)
			if err != nil {
				t.Errorf("%s: %s_%s_check: %v", s.Name, c.Table, c.Column, err)
				continue
			}
			if want := fmt.Sprintf("CHECK ((%s ~ '%s'::text))", c.Column, s.Shape); def != want {
				t.Errorf("%s: %s is %s, want %s", s.Name, c, def, want)
			}
		}
	}
}
