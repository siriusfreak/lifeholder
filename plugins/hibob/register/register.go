// Package register registers the hibob plugin (plugin.Register): a build profile that wants it
// links this package with a blank import (cmd/lifeholder/units.gen.go).
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/hibob"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(hibob.Def()) }
