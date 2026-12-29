// Package gcalendar is the Google Calendar plugin (ADR 0001, roadmap X6): the Calendar v3 client
// as the calendar module's calendar API (calendar.EventsLink). It imports only lifeholder/sdk/**.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/gcalendar/register.
package gcalendar

import (
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	calendar "github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/gcalendar/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one API call, as before the move.
const clientTimeout = time.Minute

func build(h plugin.Host) (module.Module, error) {
	host.Contribute(h, calendar.EventsLink{Provider: Manifest.ID, Clients: Factory{HTTPClient: h.HTTPClient(clientTimeout)}})
	return &Module{}, nil
}

// Module is the plugin's module: it serves nothing itself (calendar serves the days and settings).
type Module struct{ module.Base }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
