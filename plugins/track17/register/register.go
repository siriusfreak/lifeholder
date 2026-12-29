// Package register registers the 17TRACK carrier plugin (plugin.Register): a build profile that
// wants it links this package with a blank import (cmd/lifeholder/units.gen.go).
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/track17"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(track17.Def()) }
