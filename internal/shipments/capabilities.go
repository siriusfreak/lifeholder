package shipments

import (
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.EventHandlerProvider  = (*Module)(nil)
	_ module.ToolTaintProvider     = (*Module)(nil)
	_ module.HealthSourcesProvider = (*Module)(nil)
)

// EventHandlers implements module.EventHandlerProvider: EventHandler.
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.EventHandler()} }

// ToolTaint implements module.ToolTaintProvider: parcels are read from the owner's mail.
func (*Module) ToolTaint() agenttools.SourceTable {
	return agenttools.SourceTable{"list_shipments": {Mail: true}}
}

// HealthSources implements module.HealthSourcesProvider: the carrier tracking (DHL's API among
// them); it only polls while parcels are on the way, so it sets no freshness expectation.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "dhl", Kinds: []string{"shipments.track", "shipments.poll", "shipments.poll_user"},
		Integration: true, PerMember: true}}
}
