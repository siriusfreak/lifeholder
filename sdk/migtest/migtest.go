package migtest

import (
	"io/fs"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// SourceOptions are what CheckSource needs besides the source.
type SourceOptions struct {
	// Ledger is the text of the source's versions.txt.
	Ledger []byte
	// LedgerOptions for CheckLedger; the zero value fits every pack and plugin.
	LedgerOptions LedgerOptions
	// Core is the core's files, for CheckAdoptable when the source adopts versions.
	Core fs.FS
	// References for CheckReferences.
	References ReferenceOptions
}

// CheckSource runs every static check of a pack's or plugin's source: its ledger, its table
// references against its Owns, its adopted files, its statements and its system-columns headers.
func CheckSource(t testing.TB, s db.Source, opts SourceOptions) {
	t.Helper()
	CheckLedger(t, s.FS, opts.Ledger, opts.LedgerOptions)
	CheckReferences(t, []db.Source{s}, opts.References)
	if len(s.Adopt) > 0 {
		for _, p := range AdoptableProblems(s, opts.Core, opts.References.Anchors) {
			t.Error(p)
		}
	}
	CheckStatements(t, s)
	CheckSystemColumns(t, s)
}
