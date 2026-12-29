// Package regimes holds the Dutch law of the core registers (ADR 0004 §5): today the consumer-contract
// law (contracts). Rent, dunning, utilities and the residence-permit readiness are NL-2's; a Dutch
// household's registers run without those legal checks until then (the registers' neutral default).
package regimes

import (
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	"github.com/siriusfreak/lifeholder/packs/nl/regimes/contracts"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// Contribute provides every Dutch regime.
func Contribute(r *pack.Registrar) {
	pack.Provide[contractlaw.Law](r, contracts.Law{})
}
