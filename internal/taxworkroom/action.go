package taxworkroom

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
)

// SetAction applies plan_arbeitszimmer (§9.74, §9.67 plan/apply): it stores (or deletes) the
// proposal owner's setup in their scope and queues the year's evaluation through the tax core.
type SetAction struct {
	store port.Store
	core  taxport.Core
}

var (
	_ actions.Action        = (*SetAction)(nil)
	_ actions.DryRunner     = (*SetAction)(nil)
	_ actions.MCPApplicable = (*SetAction)(nil)
)

// NewSetAction builds the action over the setups' store and the tax core (nil core: no evaluation
// is queued and every year counts as supported, for tests of the rows alone).
func NewSetAction(store port.Store, core taxport.Core) *SetAction {
	return &SetAction{store: store, core: core}
}

// Kind implements actions.Action.
func (*SetAction) Kind() string { return port.ActionSet }

// DiffSpec implements actions.DiffSpecer.
func (*SetAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "arbeitszimmer", Private: true}
}

// DryRunSafe implements actions.DryRunner: database rows and a River insert only.
func (*SetAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (*SetAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (*SetAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["year","setup","base"],"additionalProperties":false,
		"properties":{"year":{"type":"integer","minimum":2023,"maximum":2100},"setup":{"type":["object","null"]},
		"base":{"type":"string","pattern":"^[0-9a-f]{64}$"}}}`)
}

// Execute implements actions.Action; idempotent (a second run finds the row at its target).
func (a *SetAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p port.SetParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", taxport.ErrInvalid)
	}
	if a.core != nil && !a.core.ArbeitszimmerYear(p.Year) {
		return nil, fmt.Errorf("%w: %d", taxport.ErrUnsupported, p.Year)
	}
	if p.Setup != nil {
		p.Setup.Year = p.Year
		if err := p.Setup.Validate(); err != nil {
			return nil, err
		}
		p.Setup.Normalise()
	}
	before, err := a.store.Setup(ctx, run.Tx, p.Year)
	if err != nil {
		return nil, err
	}
	ch := port.SetChange{Year: p.Year, Before: before, After: p.Setup, Outcome: "unchanged"}
	if !bytes.Equal(port.JSON(before), port.JSON(p.Setup)) {
		if port.Digest(before) != p.Base {
			return nil, fmt.Errorf("%w: the Arbeitszimmer changed since this was planned; plan it again", taxport.ErrInvalid)
		}
		if p.Setup == nil {
			if _, err := a.store.Delete(ctx, run.Tx, p.Year); err != nil {
				return nil, err
			}
		} else if err := a.store.Put(ctx, run.Tx, run.Scope, *p.Setup); err != nil {
			return nil, err
		}
		ch.Outcome = "changed"
		if a.core != nil {
			if err := a.core.QueueEvaluate(ctx, run.Tx, run.Scope, p.Year); err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(port.SetResult{Changes: []port.SetChange{ch}})
}

// Revert implements actions.Action: the row gets its earlier state back while it is still what the
// action left; one the person changed since is left alone.
func (a *SetAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r port.SetResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", taxport.ErrInvalid)
	}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		now, err := a.store.Setup(ctx, run.Tx, ch.Year)
		if err != nil {
			return err
		}
		if !bytes.Equal(port.JSON(now), port.JSON(ch.After)) {
			run.Skip(fmt.Sprintf("arbeitszimmer:%d", ch.Year), actions.SkipChangedSince)
			continue
		}
		if ch.Before == nil {
			if _, err := a.store.Delete(ctx, run.Tx, ch.Year); err != nil {
				return err
			}
		} else if err := a.store.Put(ctx, run.Tx, run.Scope, *ch.Before); err != nil {
			return err
		}
		if a.core != nil {
			if err := a.core.QueueEvaluate(ctx, run.Tx, run.Scope, ch.Year); err != nil {
				return err
			}
		}
	}
	return nil
}
