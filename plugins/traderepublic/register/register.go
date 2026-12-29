// Package register registers the Trade Republic plugin (plugin.Register): a build profile that
// wants it links this package with a blank import (server/wire_invest.go). The plugin's own
// package registers nothing, so its tests compose it only when they ask for it.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/traderepublic"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(traderepublic.Def()) }
