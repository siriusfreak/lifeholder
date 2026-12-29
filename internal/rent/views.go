package rent

import (
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
)

// shownSteps are the steps of the tenancy both APIs answer with: dismissed proposals left out.
func (v LeaseView) shownSteps() []Step {
	out := make([]Step, 0, len(v.Steps))
	for _, s := range v.Steps {
		if s.Status != StepDismissed {
			out = append(out, s)
		}
	}
	return out
}

// shownRequests are the tenancy's requests newest first, each with its check (computed when the
// view has none).
func (v LeaseView) shownRequests() []RequestView {
	out := make([]RequestView, 0, len(v.Requests))
	for i := len(v.Requests) - 1; i >= 0; i-- {
		r := v.Requests[i]
		c, ok := v.Checks[r.ID]
		if !ok {
			c = v.lawOrNeutral().CheckRequest(v.Lease, r)
		}
		out = append(out, RequestView{Request: r, Check: c})
	}
	return out
}

// lawOrNeutral is the law the view was computed with.
func (v LeaseView) lawOrNeutral() rentlaw.Law {
	if v.law == nil {
		return neutralLaw{}
	}
	return v.law
}
