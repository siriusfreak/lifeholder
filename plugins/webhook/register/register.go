// Package register registers the webhook channel (plugin.Register): the official build links it
// with a blank import (cmd/lifeholder/units.gen.go).
package register

import (
	"github.com/siriusfreak/lifeholder/plugins/webhook"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

func init() { plugin.Register(webhook.Def()) }
