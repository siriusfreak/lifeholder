package anthropic

import (
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Unit is the plugin's id, its manifest's.
const Unit = "anthropic"

// Def is the plugin's definition; lifeholder/plugins/anthropic/register registers it with Spec.
//
// The unit itself holds no state: its module is what the startup report and Settings → System list
// (enabled, or not configured without ANTHROPIC_API_KEY), and LIFEHOLDER_DISABLE=anthropic turns
// the provider off. The provider is built by the platform before any unit (every unit's host hands
// out an extractor over it), from Spec.
func Def() plugin.Def {
	return plugin.Def{Manifest: Manifest, Build: build}
}

// build checks the settings the provider reads; the required key is the host's to check.
func build(h plugin.Host) (module.Module, error) {
	if _, err := EffortFrom(h.Config().Get); err != nil {
		return nil, err
	}
	return Module{}, nil
}

// Module is the plugin's module: no routes, jobs or tools of its own.
type Module struct{ module.Base }

// Name implements module.Module.
func (Module) Name() string { return Unit }

// Routes implements module.Module: none.
func (Module) Routes(*http.ServeMux, httpx.Chain) {}
