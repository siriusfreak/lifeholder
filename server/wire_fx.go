package server

import (
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/fx"
)

// wireFX builds the euro reference rates module (§9.53): the daily fx.sync job copies the ECB's
// fixings (www.ecb.europa.eu/stats/eurofxref: two fixed public files; FX_ECB_URL overrides the
// base, "off" stops syncing — stored rates still convert). Module.Service() is fx/port.Reader for
// the money views and fees.Rates for the fee audit.
func wireFX(d wireDeps) (*fx.Module, error) {
	deps := fx.Deps{DB: d.Pools.ForModule(), Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger}
	base := fx.DefaultECBURL
	if d.Getenv != nil {
		if v := strings.TrimSpace(d.Getenv("FX_ECB_URL")); v != "" {
			base = v
		}
	}
	if base != "off" {
		deps.Fetcher = fx.ECB{Base: base, Client: d.HTTPClient(time.Minute)}
	}
	return fx.New(deps)
}
