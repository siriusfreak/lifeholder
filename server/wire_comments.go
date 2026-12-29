package server

import (
	"github.com/siriusfreak/lifeholder/internal/comments"
	"github.com/siriusfreak/lifeholder/sdk/refs"
)

// wireComments builds «Что это за списание?» (§9.63): comment threads on bookings, documents and
// contracts. Records are named and linked through the refs registry in the viewer's scope
// (late-bound); the person asked gets a private to-do through tasks/port (Creator + Closer), which
// notify pushes as task.created. Which records a comment may be seen with is decided by the
// migration's restrictive policies, not here.
func wireComments(d wireDeps, tasks comments.Tasks, refsOf func() *refs.Registry) (*comments.Module, error) {
	return comments.New(comments.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Refs: lazyRefs(refsOf),
		Tasks: tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger})
}
