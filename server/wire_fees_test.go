package server

import (
	"testing"

	"github.com/siriusfreak/lifeholder/internal/dunning"
)

// TestDunningContested (regression): disputed, resolved and stale (archived by the dunning run:
// time-barred or quiet, §9.42) letters claim no fees; open and paid ones do. Dismissed letters are
// skipped before. Every status is listed, so a new one has to be classified here.
func TestDunningContested(t *testing.T) {
	for st, want := range map[string]bool{dunning.StatusOpen: false, dunning.StatusPaid: false,
		dunning.StatusDisputed: true, dunning.StatusResolved: true, dunning.StatusStale: true,
		dunning.StatusDismissed: false} {
		if got := dunningContested(st); got != want {
			t.Errorf("%s: %v", st, got)
		}
	}
}
