package fx

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var _ module.HealthSourcesProvider = (*Module)(nil)

// HealthSources implements module.HealthSourcesProvider: the ECB's daily reference rates.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "ecb", Kinds: []string{"fx.sync"}, StaleAfter: 4 * 24 * time.Hour, Integration: true}}
}
