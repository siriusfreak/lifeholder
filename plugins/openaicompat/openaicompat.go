package openaicompat

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Unit is the plugin's id, its manifest's (the provider's registry id is ProviderName,
// "openai_compat": a unit id has no underscore).
const Unit = "openaicompat"

// Def is the plugin's definition; lifeholder/plugins/openaicompat/register registers it with Spec.
//
// The unit holds no state: its module is what the startup report lists (enabled, or not
// configured without OPENAI_COMPAT_BASE_URL and OPENAI_COMPAT_MODEL), and
// LIFEHOLDER_DISABLE=openaicompat turns the provider off. The provider is built by the platform
// before any unit, from Spec.
func Def() plugin.Def {
	return plugin.Def{Manifest: Manifest, Build: build}
}

func build(h plugin.Host) (module.Module, error) {
	if u, err := url.Parse(h.Config().Get("OPENAI_COMPAT_BASE_URL")); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("OPENAI_COMPAT_BASE_URL: must be an http(s) URL")
	}
	return Module{}, nil
}

// Module is the plugin's module: no routes, jobs or tools of its own.
type Module struct{ module.Base }

// Name implements module.Module.
func (Module) Name() string { return Unit }

// Routes implements module.Module: none.
func (Module) Routes(*http.ServeMux, httpx.Chain) {}
