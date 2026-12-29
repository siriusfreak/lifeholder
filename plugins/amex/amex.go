// Package amex is the American Express plugin (roadmap X7): the card's «Aktivität» download as a
// statement format of finance. It imports only lifeholder/sdk/**.
//
// The layout is data (statement.yaml, the schema of the packs' statement profiles): the German and
// the English header, «,» and «;» as separators, the XLSX twin, purchases listed positive, slash
// dates DD/MM in the German layout, the card's last digits as the account key (each supplementary
// card's too) and the three-column download told by its file name. finance's CSV and spreadsheet
// readers parse it (statements.StatementFormat); the statement needs no finish step.
//
// It registers nothing by itself: lifeholder/plugins/amex/register does, for the official build.
package amex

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

// Def is the plugin's definition; lifeholder/plugins/amex/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// Format is the plugin's statement format.
func Format() (statements.StatementFormat, error) {
	return statements.NewStatementFormat("amex/statement.yaml", layout, nil)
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
