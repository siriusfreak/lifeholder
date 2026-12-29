package payroll

import (
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.EventHandlerProvider = (*Module)(nil)
	_ module.DerivedProvider      = (*Module)(nil)
)

// EventHandlers implements module.EventHandlerProvider: EventHandler.
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.EventHandler()} }

// Derived implements module.DerivedProvider: payslips and wage certificates read from a document
// follow it (DocumentDerived).
func (*Module) Derived() module.Derived {
	return module.Derived{Documents: []module.DocumentFollower{DocumentDerived{}}}
}
