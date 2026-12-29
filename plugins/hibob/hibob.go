// Package hibob is the HiBob time-off source (roadmap X8, ARCHITECTURE.md §9.73): it contributes a
// calendar.TimeOffSource (HiBob's calendar feed and export through the calendar's kit, HiBob's
// time-off log through a parsed session) and a mail.WorkdayRule (HiBob's notice mails). It imports
// only lifeholder/sdk/**.
//
// How a session is obtained is not this plugin's business: a session adapter of another unit
// (calendar.TimeOffSession) answers calendar.APISession with provider "hibob", and the calendar
// hands the credentials to this source. The feed is fetched by the calendar's own client (the URL
// is the person's sealed credential); the time-off log by the plugin's client, which dials only the
// manifest's egress.
//
// It registers nothing by itself: lifeholder/plugins/hibob/register does, for the official build.
package hibob

import (
	"net/http"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// ID is the unit id, the source's name and a session's provider.
const ID = "hibob"

// Def is the plugin's definition; lifeholder/plugins/hibob/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

func build(h plugin.Host) (module.Module, error) {
	r := NewReader(Config{APIHosts: list(h.Getenv("HIBOB_API_HOSTS")), HTTP: h.PublicHTTPClient(time.Minute)})
	src := Source(list(h.Getenv("HIBOB_FEED_HOSTS")), r)
	host.Contribute(h, src)
	host.Contribute(h, MailRule())
	return &Module{reader: r}, nil
}

// Source is HiBob's time-off source: feeds on feedHosts and exports through the calendar's kit,
// stored as hibob; sessions through r (nil: none).
func Source(feedHosts []string, r *Reader) calendar.TimeOffSource {
	src := calendar.TimeOffSource{Name: ID, Source: calendar.SourceHiBob, FeedHosts: feedHosts,
		ParseFeed: calendar.ParseICS, ParseFile: calendar.ParseExport}
	if r != nil {
		src.ReadAPI = r.Read
	}
	return src
}

// Module is the plugin's module: it serves nothing of its own (the calendar serves the imports).
type Module struct {
	module.Base
	reader *Reader
}

// Name implements module.Module.
func (*Module) Name() string { return Manifest.ID }

// Routes implements module.Module: none.
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// Reader is the time-off log reader (tests).
func (m *Module) Reader() *Reader { return m.reader }

// list splits a comma-separated setting.
func list(v string) []string {
	var out []string
	for s := range strings.SplitSeq(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
