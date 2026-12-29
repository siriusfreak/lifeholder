// Package register registers the timeoff plugin (plugin.Register): a build profile that wants it
// links this package with a blank import (cmd/lifeholder/units.gen.go).
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/timeoff"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(timeoff.Def()) }
