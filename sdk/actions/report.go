package actions

import (
	"slices"
	"sync"
)

// Why a revert left a record alone.
const (
	SkipChangedSince = "changed_since" // someone changed it after the plan was applied
	SkipDeleted      = "deleted"       // it is gone (or no longer visible to the one reverting)
	SkipLocked       = "locked"        // a reconciliation or filing locked it since
)

// Skipped is one record a revert left as it is.
type Skipped struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

// RevertReport is what a revert did (AGENT-FIRST §1.3): the records it set back, the ones it left
// alone and why, and what it cannot undo at all (a notification sent, an external label, a
// recomputation). It is stored with the plan and shown to the person.
type RevertReport struct {
	Reverted  int       `json:"reverted"`
	Skipped   []Skipped `json:"skipped"`
	NotUndone []string  `json:"not_undone"`
}

// add merges q into r (the report of a whole session).
func (r *RevertReport) add(q RevertReport) {
	r.Reverted += q.Reverted
	r.Skipped = append(r.Skipped, q.Skipped...)
	for _, n := range q.NotUndone {
		if !slices.Contains(r.NotUndone, n) {
			r.NotUndone = append(r.NotUndone, n)
		}
	}
}

func (r RevertReport) normalized() RevertReport {
	if r.Skipped == nil {
		r.Skipped = []Skipped{}
	}
	if r.NotUndone == nil {
		r.NotUndone = []string{}
	}
	return r
}

// NotUndoer declares what reverting an action's kind never takes back.
type NotUndoer interface{ NotUndone() []string }

// reportSink collects what a Revert reports through its Run.
type reportSink struct {
	mu       sync.Mutex
	skipped  []Skipped
	reverted int
	counted  bool
}

// Skip records that Revert left the record ref (kind:id) as it is, with a Skip* reason. Revert
// implementations call it wherever they leave a record alone, so the person sees what was not set
// back; outside a revert (nil sink) it does nothing.
func (r Run) Skip(ref, reason string) {
	if r.report == nil {
		return
	}
	r.report.mu.Lock()
	defer r.report.mu.Unlock()
	r.report.skipped = append(r.report.skipped, Skipped{Ref: ref, Reason: reason})
}

// Reverted records that Revert set n records back. Without any call the report counts the plan's
// changed records minus the skipped ones.
func (r Run) Reverted(n int) {
	if r.report == nil {
		return
	}
	r.report.mu.Lock()
	defer r.report.mu.Unlock()
	r.report.reverted += n
	r.report.counted = true
}

// report is the final report of a revert of a plan with diff rows.
func (s *reportSink) report(rows []DiffRow, notUndone []string) RevertReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := RevertReport{Reverted: s.reverted, Skipped: slices.Clone(s.skipped), NotUndone: slices.Clone(notUndone)}
	if !s.counted {
		skipped := map[string]bool{}
		for _, sk := range s.skipped {
			skipped[sk.Ref] = true
		}
		seen := map[string]bool{}
		for _, r := range rows {
			k := r.recordKey()
			if seen[k] || (r.Ref() != "" && skipped[r.Ref()]) || (r.ID == "" && skipped[r.Entity+":"+r.Label]) {
				continue
			}
			seen[k] = true
			out.Reverted++
		}
	}
	return out.normalized()
}
