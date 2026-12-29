// Package timeoff is the generic time-off source (roadmap X8, ARCHITECTURE.md §9.73): an HR
// system's calendar feed (ICS) on a host the operator lists, and its export of approved leave (CSV
// or XLSX), both read with the calendar's kit and stored as source timeoff. HiBob has a source of
// its own (plugins/hibob). It imports only lifeholder/sdk/**.
//
// It registers nothing by itself: lifeholder/plugins/timeoff/register does, for the official build.
package timeoff

import (
	"net/http"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// ID is the unit id, the source's name and the key its rows store.
const ID = "timeoff"

// Def is the plugin's definition; lifeholder/plugins/timeoff/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

func build(h plugin.Host) (module.Module, error) {
	var hosts []string
	for s := range strings.SplitSeq(h.Getenv("TIMEOFF_FEED_HOSTS"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			hosts = append(hosts, s)
		}
	}
	host.Contribute(h, Source(hosts))
	return &Module{}, nil
}

// Source is the generic time-off source: feeds on feedHosts (none: no feeds) and exports.
func Source(feedHosts []string) calendar.TimeOffSource {
	src := calendar.TimeOffSource{Name: ID, Source: calendar.Source(ID), ParseFile: calendar.ParseExport}
	if len(feedHosts) > 0 {
		src.FeedHosts, src.ParseFeed = feedHosts, calendar.ParseICS
	}
	return src
}

// Module is the plugin's module: it declares its source key and serves nothing of its own.
type Module struct{ module.Base }

// Name implements module.Module.
func (*Module) Name() string { return Manifest.ID }

// Routes implements module.Module: none.
func (*Module) Routes(*http.ServeMux, httpx.Chain) {}

// Vocabulary implements vocab.Provider: the source key of its rows and of the days they decide.
func (*Module) Vocabulary() []vocab.Entry {
	return append(vocab.Values(calendar.SetEvidenceSource, ID), vocab.Values(calendar.SetDaySource, ID)...)
}
