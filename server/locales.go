package server

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// localesProvider is a unit with message overlays of its own (ADR 0009 §2 step 2): Locales holds
// <locale>.yaml files (a flat map of key: text) at its root for the unit's catalogue, the one
// registered under the unit's id (i18n.Register). A module implements it from its package (an
// embedded locales/ folder); a plugin hands it over in Def.Locales; a pack implements it on its
// pack.Pack.
type localesProvider interface {
	Locales() fs.FS
}

// loadUnitLocales overlays every unit's locales onto its catalogue in i18n.Default(): the modules'
// of the set, the plugins' definitions and the enabled packs'. A unit with overlays but no
// catalogue, an overlay of a key its catalogue lacks, or a file that is no locale stops the start,
// naming the unit; the English texts stay those of Go.
func loadUnitLocales(set *module.Set, comps []component, packs *pack.Set) error {
	sources := map[string]fs.FS{}
	var order []string
	add := func(unit string, fsys fs.FS) {
		if fsys == nil {
			return
		}
		if _, dup := sources[unit]; !dup {
			order = append(order, unit)
		}
		sources[unit] = fsys
	}
	defs := map[string]*plugin.Def{}
	for _, c := range comps {
		if c.plugin != nil {
			defs[c.name] = c.plugin
		}
	}
	for _, m := range set.Modules() {
		if p, ok := m.(localesProvider); ok {
			add(m.Name(), p.Locales())
		}
		if d := defs[m.Name()]; d != nil {
			add(m.Name(), d.Locales)
		}
	}
	for _, id := range packs.IDs() {
		if p, ok := pack.Lookup(id); ok {
			if lp, ok := p.(localesProvider); ok {
				add(id, lp.Locales())
			}
		}
	}
	var errs []error
	for _, unit := range order {
		c, ok := i18n.Default().Catalogue(unit)
		if !ok {
			errs = append(errs, fmt.Errorf("unit %s has locales but registers no catalogue of its own (i18n.Register(%q, ...))", unit, unit))
			continue
		}
		if err := c.LoadOverlays(sources[unit], "."); err != nil {
			errs = append(errs, fmt.Errorf("unit %s: %w", unit, err))
		}
	}
	return errors.Join(errs...)
}
