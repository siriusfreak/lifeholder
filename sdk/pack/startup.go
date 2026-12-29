package pack

import (
	"context"
	"log/slog"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

// Startup chooses and enables the installation's packs, once per process, after the core
// migrations and before anything reads a region, a zone default or a pack: LoadConfig,
// HouseholdCountries, Select and Enable over the compiled packs. newHousehold is the country the
// first household of a fresh database will get (identity's defaults: HOUSEHOLD_COUNTRY, else its
// built-in one). It logs the choice, and warns about household countries without an enabled pack
// (their households run on the country-neutral defaults). Every entry point that builds modules
// calls it (serve, verify, seed-demo), so that they all compute with the same calendars.
func Startup(ctx context.Context, getenv func(string) string, d db.DB, newHousehold string, logger *slog.Logger) (*Set, error) {
	if logger == nil {
		logger = slog.Default()
	}
	cfg, err := LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	countries, err := HouseholdCountries(ctx, d)
	if err != nil {
		return nil, err
	}
	sel, err := Select(cfg, countries, newHousehold)
	if err != nil {
		return nil, err
	}
	set, err := Enable(sel.IDs, Options{})
	if err != nil {
		return nil, err
	}
	logger.InfoContext(ctx, "packs enabled", "packs", sel.IDs, "from", sel.From, "compiled", compiled.ids())
	if len(sel.Unserved) > 0 {
		logger.WarnContext(ctx, "pack: households of a country without an enabled pack run on the country-neutral defaults",
			"countries", sel.Unserved, "enabled", sel.IDs)
	}
	return set, nil
}
