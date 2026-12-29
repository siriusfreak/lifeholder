package shipments

import (
	"slices"
)

// The adapter kit (§9.9): what a carrier adapter outside this package is built on and from. The
// carrier plugins (DHL, the official GLS API, 17TRACK: plugins/dhl, plugins/gls, plugins/track17)
// build on it and contribute an Adapter (adapters.go); an optional adapter of an overlay build
// registers an AdapterFactory with the composition root, which builds it next to the plugins'
// and lists its service in system_status.

// builtinServices are the first-party carrier plugins' adapters, listed in system_status (as
// not_configured) also while their plugin is absent.
var builtinServices = []AdapterService{{Name: "dhl", Carrier: DHL}, {Name: "gls", Carrier: GLS}, {Name: "17track"}}

// listedServices are the built-in services plus extra, in the carriers' display order.
func listedServices(extra []AdapterService) []AdapterService {
	out := slices.Concat(builtinServices, extra)
	rank := func(s AdapterService) int {
		if i := slices.Index(AllCarriers, s.Carrier); i >= 0 && s.Carrier != "" {
			return i
		}
		return len(AllCarriers)
	}
	slices.SortStableFunc(out, func(a, b AdapterService) int { return rank(a) - rank(b) })
	return out
}
