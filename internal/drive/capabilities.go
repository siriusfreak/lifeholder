package drive

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var _ module.HealthSourcesProvider = (*Module)(nil)

// HealthSources implements module.HealthSourcesProvider: Google Drive, the member's own connection.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "drive", Kinds: []string{"drive.sync", "drive.poll"}, StaleAfter: 24 * time.Hour,
		Integration: true, PerMember: true}}
}
