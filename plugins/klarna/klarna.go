// Package klarna is the Klarna plugin (roadmap X7, ARCHITECTURE §9.98): Klarna's lump debits split
// by the orders they paid. It imports only lifeholder/sdk/**.
//
// Klarna pays shops for its customer and later collects several orders with one SEPA debit that
// names no shop («Klarna Bank AB», «Purchase at Klarna»); the owner's mailbox has a mail per order
// paid that way («We got your full <shop> payment»), on the day of the debit or up to about a week
// after it. The orders a debit paid are the bank-paid payments (not «Klarna balance») of a few days
// around it whose amounts sum to the debit to the cent.
//
// The plugin contributes that knowledge as finance's lumpdebits.LumpDebitSplitter: which bookings
// are Klarna's lump debits and which name their shop, the orders the mails stand for, the subset sum.
// finance reads the owner's own bookings and Klarna mails (mail's reader, mail.KlarnaMails), plans
// the split of each debit its orders pay exactly (finance.klarna_split, approved by the person in
// the app), lists the rest in finance_review and applies the split.
//
// It registers nothing by itself: lifeholder/plugins/klarna/register does, for the official build.
package klarna

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/finance/lumpdebits"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/klarna/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

func build(h plugin.Host) (module.Module, error) {
	host.Contribute[lumpdebits.LumpDebitSplitter](h, Splitter{})
	return &Module{}, nil
}

// Module is the plugin's module: it serves nothing of its own (finance plans, reviews and applies
// the splits).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
