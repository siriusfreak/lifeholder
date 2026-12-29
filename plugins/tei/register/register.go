// Package register registers the TEI plugin (plugin.Register) and its embedding server
// (embed.RegisterProvider): a build profile that wants it links this package with a blank import.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/tei"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() {
	plugin.Register(tei.Def())
	embed.RegisterProvider(tei.Provider())
}
