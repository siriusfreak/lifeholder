package calendar

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.MultipartRoutes       = (*Module)(nil)
	_ module.ToolTaintProvider     = (*Module)(nil)
	_ module.HealthSourcesProvider = (*Module)(nil)
)

// MultipartPrefixes implements module.MultipartRoutes: the HiBob calendar file (POST
// /api/calendar/sources/hibob-file, and UploadPath below it).
func (*Module) MultipartPrefixes() []string { return []string{"/api/calendar/sources/hibob-file"} }

// ToolTaint implements module.ToolTaintProvider: the workdays' reasons are read from the owner's
// mail.
func (*Module) ToolTaint() agenttools.SourceTable {
	return agenttools.SourceTable{ToolListWorkdays: {Mail: true}}
}

// HealthSources implements module.HealthSourcesProvider: Google Calendar, the member's own
// connection.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "calendar", Kinds: []string{"calendar.sync", "calendar.poll"}, StaleAfter: 48 * time.Hour,
		Integration: true, PerMember: true}}
}
