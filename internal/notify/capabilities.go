package notify

import (
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.EventHandlerProvider = (*Module)(nil)
	_ module.PublicRouter         = (*Module)(nil) // PublicRoutes
)

// EventHandlers implements module.EventHandlerProvider: EventHandler.
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.EventHandler()} }
