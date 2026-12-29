// Package regimes holds the German law of the core registers (ADR 0004 §5): one package per regime,
// each the code that judged the register before packs, moved here unchanged (K9; dunning K9b). Contribute hands
// them to the pack registry; a household of another country gets none of them, and its registers
// run without legal checks.
package regimes

import (
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/contracts"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/dunning"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/inventory"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/permits"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/rent"
	"github.com/siriusfreak/lifeholder/packs/de/regimes/utilities"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// Contribute provides every German regime.
func Contribute(r *pack.Registrar) {
	pack.Provide[contents.Check](r, inventory.Check{})
	pack.Provide[contractlaw.Law](r, contracts.Law{})
	pack.Provide[dunninglaw.Law](r, dunning.Law{})
	pack.Provide[rentlaw.Law](r, rent.Law{})
	pack.Provide[residencelaw.Law](r, permits.Law{})
	pack.Provide[utilitylaw.Law](r, utilities.Law{})
}
