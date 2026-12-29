// Package register registers the Enable Banking plugin (plugin.Register): a build profile that
// wants it links this package with a blank import (cmd/lifeholder/units.gen.go). The
// plugin's own package registers nothing, so its tests compose it only when they ask for it.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/enablebanking"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(enablebanking.Def()) }
