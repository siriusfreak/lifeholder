// Package register registers the example plugin (plugin.Register): a build profile that wants it
// links this package with a blank import. The plugin's own package registers nothing, so its tests
// and the composition root's compose it only when they ask for it.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/example"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(example.Def()) }
