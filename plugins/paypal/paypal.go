// Package paypal is the PayPal plugin (roadmap X7): the «Aktivitäten» download as a statement format
// of finance. It imports only lifeholder/sdk/**.
//
// The layout is data (statement.yaml, the schema of the packs' statement profiles): the German CSV
// layout (comma-separated, quoted, decimal comma, DD.MM.YYYY), the amount «Netto» (what the balance
// moved: gross plus fee), only completed rows, no «Memo» rows (authorisations, information). The
// statement becomes a wallet account (kind wallet), so finance's pairing links its funding lines
// («Allgemeine Abbuchung – Bankkonto») with the bank's PayPal debits and a purchase counts once. The
// finish step (finish.go) completes the statement.
//
// It registers nothing by itself: lifeholder/plugins/paypal/register does, for the official build.
package paypal

import (
	_ "embed"
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/finance/statements"
)

//go:generate go run lifeholder/cmd/lhgen unit .

//go:embed statement.yaml
var layout []byte

// Def is the plugin's definition; lifeholder/plugins/paypal/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// Format is the plugin's statement format: the layout and its finish step.
func Format() (statements.StatementFormat, error) {
	return statements.NewStatementFormat("paypal/statement.yaml", layout, Finish)
}

func build(h plugin.Host) (module.Module, error) {
	f, err := Format()
	if err != nil {
		return nil, err
	}
	host.Contribute(h, f)
	return &Module{}, nil
}

// Module is the plugin's module: it serves nothing of its own (finance imports the files).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
