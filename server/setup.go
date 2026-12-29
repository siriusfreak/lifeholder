package server

import (
	"context"
	"log/slog"
	"strings"

	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// The first-run setup of a fresh installation (ADR 0004 §4, ADR 0008 §8, H5b): the owner of its
// first household chooses the country pack once, in place of the app; identity stores the choice
// and asks the process to restart, and the next start enables what was chosen.

// firstRunSetup is what the root offers identity: the setup is offered unless the operator chose
// already (LIFEHOLDER_PACKS, HOUSEHOLD_COUNTRY or HOUSEHOLD_REGION) or the process runs the demo,
// with the compiled packs, the packs this process enabled and the restart hook.
func firstRunSetup(cfg config.Config, getenv, packsEnv func(string) string, packs *pack.Set, restart func()) (identity.SetupConfig, error) {
	pc, err := pack.LoadConfig(packsEnv)
	if err != nil {
		return identity.SetupConfig{}, err
	}
	blank := func(v string) bool { return strings.TrimSpace(v) == "" }
	offer := !(cfg.Demo || cfg.AuthMode == config.AuthDemo) && blank(packsEnv(pack.EnvPacks)) &&
		blank(getenv("HOUSEHOLD_COUNTRY")) && blank(getenv("HOUSEHOLD_REGION"))
	var compiled []identity.SetupPack
	for _, m := range pack.Compiled() {
		compiled = append(compiled, identity.SetupPack{ID: m.ID, Country: m.Country, Region: m.Defaults.Region,
			Timezone: m.Defaults.TimeZone, Currency: m.Defaults.Currency})
	}
	return identity.SetupConfig{Offer: offer, Packs: compiled, Enabled: packs.IDs(), MultiCountry: pc.MultiCountry,
		Restart: restart}, nil
}

// firstRunPacksEnv is getenv as pack.Startup reads it: when the owner chose no country pack in the
// first-run setup (identity.NoPackChosen) and LIFEHOLDER_PACKS names nothing, it reads "none"; an
// explicit LIFEHOLDER_PACKS always wins.
func firstRunPacksEnv(ctx context.Context, getenv func(string) string, d identity.DB, logger *slog.Logger) (func(string) string, error) {
	if strings.TrimSpace(getenv(pack.EnvPacks)) != "" {
		return getenv, nil
	}
	none, err := identity.NoPackChosen(ctx, d)
	if err != nil || !none {
		return getenv, err
	}
	logger.Info("packs: the first-run setup chose no country pack", "packs", "none")
	return func(k string) string {
		if k == pack.EnvPacks {
			return "none"
		}
		return getenv(k)
	}, nil
}
