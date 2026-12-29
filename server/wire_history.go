package server

import (
	"github.com/siriusfreak/lifeholder/internal/history"
)

// wireHistory builds the change history «История» (§9.55): the records' history and "revert this run",
// read and written in the caller's scope; the nightly prune fans out over members.
func wireHistory(d wireDeps) (*history.Module, error) {
	return history.New(history.Deps{DB: d.Pools.ForModule(), Jobs: d.Jobs, Clock: clockFunc(d.Now),
		Location: d.Loc, Logger: d.Logger})
}
