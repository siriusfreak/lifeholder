// Package register registers the Google accounts plugin (plugin.Register): a build profile that
// wants it links this package with a blank import (cmd/lifeholder/units.gen.go). The plugin's
// own package registers nothing, so its tests compose it only when they ask for it.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/google"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(google.Def()) }
