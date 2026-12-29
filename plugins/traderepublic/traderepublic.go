// Package traderepublic is the Trade Republic plugin (ADR 0001, roadmap X5): the reader of Trade
// Republic's «Transaktionsexport» (Parse), contributed to invest's extension point for brokers
// (invest.BrokerSource{Statement}). It imports only lifeholder/sdk/**.
//
// invest keeps the account (created on the first upload, domestic: Trade Republic withholds the
// German capital tax), the upload routes and RPCs, the preview, the stored events, the positions and
// the ledger. The plugin reads the file and nothing else: no network, no tables.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/traderepublic/register.
package traderepublic

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/traderepublic/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// Source is the plugin's contribution (also for tests that compose invest without a host).
func Source() invest.BrokerSource {
	return invest.BrokerSource{Broker: invest.BrokerTradeRepublic, Unit: Manifest.ID, Statement: Parse}
}

func build(h plugin.Host) (module.Module, error) {
	host.Contribute(h, Source())
	return &Module{}, nil
}

// Module is the plugin's module: it declares the broker's keys (its vocabulary) and serves nothing
// itself.
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

// Vocabulary implements vocab.Provider: the broker and the source of its file.
func (m *Module) Vocabulary() []vocab.Entry {
	src := string(invest.SourceTRCSV)
	out := vocab.Values(invest.SetBroker, string(invest.BrokerTradeRepublic))
	out = append(out, vocab.Values(invest.SetImportSource, src)...)
	return append(out, vocab.Values(invest.SetEventSource, src)...)
}
