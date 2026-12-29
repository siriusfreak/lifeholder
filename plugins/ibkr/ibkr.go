// Package ibkr is the Interactive Brokers plugin (ADR 0001, roadmap X5): the client of IBKR's Flex
// Web Service (SendRequest, then GetStatement until the statement is generated; 1 request per
// second, 10 per minute) and the reader of the Activity Flex XML it answers (ReadStatements),
// contributed to invest's extension point for brokers (invest.BrokerSource{Feed, ReadFeed}). It
// imports only lifeholder/sdk/**.
//
// invest keeps everything else: the members' Flex connections (token sealed, query id), the
// daily sync job (invest.ibkr_daily, INVEST_IBKR_SYNC_TIME) and the on-demand ones, the ranges a
// sync asks for, the merging of the statements a response holds (invest.MergeFlexStatements), the
// reconciliation with IBKR's open positions, the accounts and events and every route and RPC. Only a member's token, query id and the range
// leave the house, to the Flex Web Service.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/ibkr/register.
package ibkr

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// KeyFlexURL is the Flex Web Service's address (alias INVEST_IBKR_FLEX_URL).
const KeyFlexURL = "IBKR_FLEX_URL"

// Def is the plugin's definition; lifeholder/plugins/ibkr/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one call; a statement of a year is generated in minutes, which the polls
// of one Fetch wait out between calls.
const clientTimeout = 60 * time.Second

// build makes the client and contributes it as IBKR's statement feed.
func build(h plugin.Host) (module.Module, error) {
	base, err := flexURL(h.Manifest(), h.Config().Get(KeyFlexURL))
	if err != nil {
		return nil, err
	}
	c := NewFlexClient(base, h.HTTPClient(clientTimeout))
	host.Contribute(h, source(c))
	return &Module{client: c}, nil
}

// source is the plugin's contribution: the client as IBKR's statement feed and ReadStatements as
// the reader of what it fetches.
func source(feed invest.FlexFetcher) invest.BrokerSource {
	return invest.BrokerSource{Broker: invest.BrokerIBKR, Unit: Manifest.ID, Feed: feed, ReadFeed: ReadStatements}
}

// flexURL checks the address: an https URL on a host of the egress (the host's clients refuse any
// other when they dial, so the start stops rather than every sync).
func flexURL(m plugin.Manifest, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", fmt.Errorf("ibkr: %s (or INVEST_IBKR_FLEX_URL) must be an https URL", KeyFlexURL)
	}
	if !m.EgressAllows(u.Hostname()) {
		return "", fmt.Errorf("ibkr: %s: host %s is not in the plugin's egress (%v)", KeyFlexURL, u.Hostname(), m.Egress)
	}
	return raw, nil
}

// Module is the plugin's module: it declares the broker's keys (its vocabulary) and serves nothing
// itself (invest serves the connections, the syncs and the imports).
type Module struct {
	module.Base
	client *FlexClient
}

// Client is the Flex client the plugin contributed.
func (m *Module) Client() *FlexClient { return m.client }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

// Vocabulary implements vocab.Provider: the broker and the source of its statements.
func (m *Module) Vocabulary() []vocab.Entry {
	src := string(invest.SourceIBKR)
	out := vocab.Values(invest.SetBroker, string(invest.BrokerIBKR))
	out = append(out, vocab.Values(invest.SetImportSource, src)...)
	out = append(out, vocab.Values(invest.SetEventSource, src)...)
	return append(out, vocab.Values(invest.SetPriceSource, src)...)
}
