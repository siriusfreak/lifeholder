package tei

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Unit is the plugin's id, its manifest's.
const Unit = "tei"

// Def is the plugin's definition; lifeholder/plugins/tei/register registers it with Provider.
//
// The unit holds no state: its module is what the startup report lists (enabled, or not
// configured without EMBED_URL), and LIFEHOLDER_DISABLE=tei turns the embeddings off (search is
// full-text only then). The clients are built by the platform from Provider.
func Def() plugin.Def {
	return plugin.Def{Manifest: Manifest, Build: build}
}

func build(h plugin.Host) (module.Module, error) {
	if u, err := url.Parse(h.Config().Get("EMBED_URL")); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("EMBED_URL: must be an http(s) URL")
	}
	return Module{}, nil
}

// Module is the plugin's module: no routes, jobs or tools of its own.
type Module struct{ module.Base }

// Name implements module.Module.
func (Module) Name() string { return Unit }

// Routes implements module.Module: none.
func (Module) Routes(*http.ServeMux, httpx.Chain) {}

// Provider is the TEI server for the platform's embed registry: configured by EMBED_URL, one
// client per Options (the index's backlog and the queries have their own).
func Provider() embed.ProviderSpec {
	return embed.ProviderSpec{ID: Unit, Unit: Unit, Rank: 10,
		Configured: func(cfg embed.Config) bool { return cfg.URL != "" },
		New: func(cfg embed.Config, o embed.Options) (embed.Embedder, error) {
			var opts []TEIOption
			if o.HTTPClient != nil {
				opts = append(opts, WithHTTPClient(o.HTTPClient))
			}
			if o.Attempts > 0 {
				opts = append(opts, WithRetry(o.Attempts, o.Backoff))
			}
			if o.BatchSize > 0 || o.BatchTokens > 0 {
				opts = append(opts, WithBatchLimits(o.BatchSize, o.BatchTokens))
			}
			return NewTEI(cfg.URL, cfg.Model, cfg.Dim, opts...), nil
		}}
}
