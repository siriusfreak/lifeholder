package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
)

// A security classified (plan_fund_type, §9.84) re-evaluates the owner's open years, so R025
// unclassified_fund and the capital figures follow without waiting for the nightly run.
func TestInstrumentUpdatedReevaluates(t *testing.T) {
	f := newRegisterFixture(t)
	h := NewEventHandler(f.db, f.jobs, f.svc.sources, func() time.Time { return today }, discard)
	if err := h.HandleEvent(context.Background(), events.Event{Kind: evInvestInstrument, OwnerID: f.hh.A.UserID,
		HouseholdID: f.hh.A.HouseholdID, SubjectID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range f.jobs.args {
		if e, ok := a.(EvaluateArgs); ok {
			n++
			if e.UserID != f.hh.A.UserID {
				t.Errorf("evaluation for %v", e.UserID)
			}
		}
	}
	if n != 2 {
		t.Errorf("evaluations = %d, want this and last year", n)
	}
}
