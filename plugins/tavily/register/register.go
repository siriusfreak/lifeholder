// Package register registers the Tavily plugin (plugin.Register) and its web search
// (agent.RegisterWebSearch): a build profile that wants it links this package with a blank import.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/tavily"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/agent"
)

func init() {
	plugin.Register(tavily.Def())
	agent.RegisterWebSearch(tavily.WebSearch())
}
