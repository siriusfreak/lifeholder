// Package port is what other modules may import from pipelines (§9.7). Actions executed from a rule
// run use it to publish their events as consequences of the triggering event, so the dispatcher can
// cut rule → action → event loops at depth 3 (§9.2).
package port

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
)

// Cause is the event that made a rule propose an action.
type Cause struct {
	EventID       uuid.UUID
	CorrelationID uuid.UUID
	Depth         int
}

// Apply makes e a consequence of the cause (same correlation, one level deeper) and marks it as
// published by the executed proposal.
func (c Cause) Apply(e events.Event, proposalID uuid.UUID) events.Event {
	e = e.CausedBy(events.Event{ID: c.EventID, CorrelationID: c.CorrelationID, Depth: c.Depth})
	e.Origin = fmt.Sprintf("action:%s", proposalID)
	return e
}

// Causes finds the cause of a proposal in the executing action's transaction (the proposal owner's
// scope). ok is false for proposals that did not come from a rule run (chat, agent).
type Causes interface {
	CauseOf(ctx context.Context, tx pgx.Tx, proposalID uuid.UUID) (c Cause, ok bool, err error)
}
