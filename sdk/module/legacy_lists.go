package module

import (
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
)

// Legacy is a capability the composition root supplies on behalf of a module whose package does not
// implement it yet (docs/roadmap.md F1): the packages other work packages own while the capabilities
// arrive (tax, identity, home, settle), and modules whose packages that work did not touch. The
// root holds the module instances, so each module's component contributes its entries
// (server/components.go: hostImpl.supply); this file gives them their types.
//
// An entry counts exactly as if the module implemented the capability itself: the collectors
// attribute its values to Module and keep module order. Moving a capability into its module is one
// method in the module's package and deleting its entry in the root; Capabilities refuses
// a module that has both, and Set.CheckSupplied an entry that no collector read (a value of none of
// the types below, which would be dropped without a word).
type Legacy struct {
	// Module is the name of the module the values belong to; it must be in the set.
	Module string
	// Value implements one or more capability interfaces: usually one of the list types below.
	Value any
}

// Handlers supplies EventHandlerProvider: a module's dispatcher handlers (nil ones are skipped).
type Handlers []events.Handler

// EventHandlers implements EventHandlerProvider.
func (h Handlers) EventHandlers() []events.Handler { return h }

// Prefixes supplies MultipartRoutes: a module's multipart upload prefixes.
type Prefixes []string

// MultipartPrefixes implements MultipartRoutes.
func (p Prefixes) MultipartPrefixes() []string { return p }

// Taint supplies ToolTaintProvider: what a module's tools' results can carry. A MailScope supplies
// MailScopeProvider as it is.
type Taint agenttools.SourceTable

// ToolTaint implements ToolTaintProvider.
func (t Taint) ToolTaint() agenttools.SourceTable { return agenttools.SourceTable(t) }

// HealthSources supplies HealthSourcesProvider: a module's sources of system health.
type HealthSources []HealthSource

// HealthSources implements HealthSourcesProvider.
func (h HealthSources) HealthSources() []HealthSource { return h }
