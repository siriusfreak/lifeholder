// Package register registers the Anthropic plugin (plugin.Register) and its LLM provider
// (llm.RegisterBackend): a build profile that wants it links this package with a blank import.
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/anthropic"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() {
	plugin.Register(anthropic.Def())
	llm.RegisterBackend(anthropic.Spec())
}
