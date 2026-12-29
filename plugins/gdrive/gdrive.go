// Package gdrive is the Google Drive plugin (ADR 0001, roadmap X6): the Drive v3 client as the
// storage API of drive's folder watcher (drive.FolderLink). It imports only lifeholder/sdk/**.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/gdrive/register.
package gdrive

import (
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	drive "github.com/siriusfreak/lifeholder/sdk/ports/drive"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/gdrive/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one API call (a download of a scan included), as before the move.
const clientTimeout = 2 * time.Minute

func build(h plugin.Host) (module.Module, error) {
	host.Contribute(h, drive.FolderLink{Provider: Manifest.ID, Clients: Factory{HTTPClient: h.HTTPClient(clientTimeout)}})
	return &Module{}, nil
}

// Module is the plugin's module: it serves nothing itself (drive serves the watch settings).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
