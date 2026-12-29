// Package register registers the DHL carrier plugin (plugin.Register): a build profile that wants
// it links this package with a blank import (cmd/lifeholder/units.gen.go).
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/dhl"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(dhl.Def()) }
