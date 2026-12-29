// Package equateplus is the EquatePlus plugin (ADR 0001, roadmap X5; owner decision 11: public):
// the employee share plan platform (RSU and ESPP plans, a foreign custodian that withholds no German
// tax) as a broker of invest's extension point (invest.BrokerSource). It imports only
// lifeholder/sdk/**.
//
// The plugin reads the platform's files (Reader, contributed as the broker source's
// invest.PlanReader): the transaction history CSV (history.go), the allocations downloads and the
// Computershare confirmation of transfer (allocations.go), the «Completed transactions» workbook
// (orders.go), the «Upcoming asset availability» schedule (schedule.go) and the LLM task of release
// and sale confirmations as PDFs, equateplus_pdf.v1 (extraction.go), and it matches an allocations
// vest with the owner's payslip vests (MatchVest, vest.go: invest.VestMatcher). invest books what
// it reads: vests as acquisition lots at their value at vest (the matched payslip's RSU benefit),
// sales, transfers out of the plan. Without the plugin those imports answer not_configured, the broker is
// unknown for new accounts, and what was booked stays.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/equateplus/register.
package equateplus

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

// Def is the plugin's definition; lifeholder/plugins/equateplus/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// Source is the plugin's contribution (also for tests that compose invest without a host): the
// broker, the reader of its files and the matching of its vests with the payslips.
func Source() invest.BrokerSource {
	return invest.BrokerSource{Broker: invest.BrokerEquatePlus, Unit: Manifest.ID, Plan: Reader{}, MatchVest: MatchVest}
}

func build(h plugin.Host) (module.Module, error) {
	host.Contribute(h, Source())
	return &Module{}, nil
}

// Module is the plugin's module: it declares the broker's keys (its vocabulary) and serves nothing
// itself (invest serves the plan imports).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

// Vocabulary implements vocab.Provider: the broker and the source of its files.
func (m *Module) Vocabulary() []vocab.Entry {
	src := string(invest.SourceEquatePlus)
	out := vocab.Values(invest.SetBroker, string(invest.BrokerEquatePlus))
	out = append(out, vocab.Values(invest.SetImportSource, src)...)
	return append(out, vocab.Values(invest.SetEventSource, src)...)
}
