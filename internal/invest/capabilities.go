package invest

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.MultipartRoutes       = (*Module)(nil)
	_ module.HistoryKindsProvider  = (*Module)(nil)
	_ module.HealthSourcesProvider = (*Module)(nil)
)

// MultipartPrefixes implements module.MultipartRoutes: broker exports (POST /api/invest/imports, and
// UploadPath for the file of an RPC import) and the vest schedule (POST /api/invest/upcoming-vests).
func (*Module) MultipartPrefixes() []string {
	return []string{"/api/invest/imports", "/api/invest/upcoming-vests"}
}

// RPCHistoryKinds implements module.HistoryKindsProvider: the broker file import (CommitImport), as POST /api/invest/imports/….
func (*Module) RPCHistoryKinds() map[string]history.Kind { return RPCHistoryKinds() }

// HealthSources implements module.HealthSourcesProvider: Interactive Brokers, the member's own
// connection.
func (*Module) HealthSources() []module.HealthSource {
	return []module.HealthSource{{Key: "ibkr", Kinds: []string{"invest.ibkr_sync", "invest.ibkr_daily"}, StaleAfter: 72 * time.Hour,
		Integration: true, PerMember: true}}
}
