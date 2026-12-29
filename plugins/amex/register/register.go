// Package register registers the American Express plugin (plugin.Register): the official build
// links it with a blank import (cmd/lifeholder/units.gen.go). The plugin's own package registers
// nothing, so its tests compose it only when they ask for it.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/amex"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(amex.Def()) }
