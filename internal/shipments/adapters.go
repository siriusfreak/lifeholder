package shipments

import (
	"log/slog"
	"slices"
)

// The extension point of carrier units (ADR 0001 §4): a plugin that tracks parcels through a
// carrier's API (plugins/dhl, plugins/gls, plugins/track17) contributes an Adapter from its Build
// with host.Contribute; the composition root reads the contributions in shipments' bind and hands
// them to the module with BindAdapters, together with the optional adapters of an overlay build
// (AdapterFactory). Until then, and for every carrier nobody covers, statuses come from mail.

// BindAdapters gives the module its carrier adapters once every unit is built (the composition
// root's bind, before Start): the units' direct adapters in their order, then the overlay's
// optional ones (built here from env, with the household postcode of SHIPMENTS_RECIPIENT_PLZ; a
// unit's adapter of the same carrier wins), then the fallbacks for the carriers left. An overlay
// adapter's error stops the start. Every other carrier stays mail-only.
func (m *Module) BindAdapters(adapters []Adapter, overlay []AdapterFactory, env AdapterEnv) error {
	if env.RecipientPLZ == "" {
		env.RecipientPLZ = m.cfg.RecipientPLZ
	}
	if env.Logger == nil {
		env.Logger = m.logger
	}
	if env.Logger == nil {
		env.Logger = slog.New(slog.DiscardHandler)
	}
	logger := env.Logger
	var direct []Carrier
	covered := func(id CarrierID) bool {
		return slices.ContainsFunc(direct, func(c Carrier) bool { return c.ID() == id })
	}
	for _, a := range adapters {
		if a.Fallback {
			continue
		}
		for _, c := range a.Carriers {
			switch {
			case c == nil || !c.ID().Valid():
			case covered(c.ID()):
				logger.Info("shipments: another adapter covers this carrier; this one is not used for it",
					"carrier", string(c.ID()), "service", a.Service.Name)
			default:
				direct = append(direct, c)
			}
		}
	}
	var services []AdapterService
	for _, f := range overlay {
		services = append(services, f.Service)
		c, err := f.New(env)
		switch {
		case err != nil:
			return err
		case c == nil:
		case covered(c.ID()):
			logger.Info("shipments: a built-in adapter covers this carrier; the optional one is not used",
				"carrier", string(c.ID()), "service", f.Service.Name)
		default:
			direct = append(direct, c)
		}
	}
	all := slices.Clone(direct)
	unused := map[string]string{}
	for _, a := range adapters {
		if !a.Fallback {
			continue
		}
		carried := 0
		for _, c := range a.Carriers {
			switch {
			case c == nil || !c.ID().Valid():
			case covered(c.ID()):
				logger.Info("shipments: a direct adapter covers this carrier; the aggregator is not used for it",
					"carrier", string(c.ID()), "service", a.Service.Name)
			default:
				all = append(all, c)
				carried++
			}
		}
		if carried == 0 {
			logger.Warn("shipments: every carrier of the aggregator is covered by a direct adapter; it is unused",
				"service", a.Service.Name, "system_status", "shipments."+a.Service.Name+"_api unused")
			unused[a.Service.Name] = a.UnusedReason
		}
	}
	m.svc.carriers = NewCarriers(all...)
	m.deps.Carriers, m.deps.Services, m.deps.Unused = m.svc.carriers, services, unused
	return nil
}
