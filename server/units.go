package server

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// disableEnv names the optional units an installation leaves out (ADR 0001 §6), separated by
// commas or spaces: LIFEHOLDER_DISABLE=rent,pension.
const disableEnv = "LIFEHOLDER_DISABLE"

// buildProfile is a build profile (ADR 0001 §8): the units an image contains. Until lhbuild writes
// the profile into the binary (F9), every binary is the official one; the profile matrix
// (TestProfiles) composes the others from the test binary (withProfile).
type buildProfile struct {
	name string
	// has reports whether the profile contains the core component c.
	has func(c component) bool
	// packs is the profile's LIFEHOLDER_PACKS (pack.LoadConfig): "" chooses as the installation
	// configures it, "none" is a profile that compiles no pack. Until lhbuild leaves the packs out of
	// the binary (F9), a profile without packs is the official binary with none enabled.
	packs string
}

// profileOfficial is the image this repository builds: every first-party unit, the packs the
// installation's households need (ADR 0004 §4).
var profileOfficial = buildProfile{name: "official", has: func(component) bool { return true }}

// profileDE is the official image with the German pack named (LIFEHOLDER_PACKS=de).
var profileDE = buildProfile{name: "de", has: func(component) bool { return true }, packs: "de"}

// profileCore is the core without packs or plugins: no pack is enabled, so region.Default() is
// the country-neutral calendar and Me.packs is empty. It holds no pack module (component.pack, ADR
// 0004 §6; the official binary with no pack enabled leaves them out too, unitPlan.withPacks) and no
// plugin (component.plugin: the channels ntfy and webhook and the carriers dhl, gls and track17).
var profileCore = buildProfile{name: "core", has: func(c component) bool { return c.pack == "" && c.plugin == nil }, packs: "none"}

// packsEnv is getenv as pack.Startup reads it for the profile: its LIFEHOLDER_PACKS in place of
// the installation's, when it names one.
func (p buildProfile) packsEnv(getenv func(string) string) func(string) string {
	if p.packs == "" {
		return getenv
	}
	return func(k string) string {
		if k == pack.EnvPacks {
			return p.packs
		}
		return getenv(k)
	}
}

// unitPlan is what this process composes (ADR 0001 §6): the components of its build profile less
// the optional ones LIFEHOLDER_DISABLE names and those whose hard dependency is disabled. It is
// decided before anything is migrated or built, and it is the identity service's Units port: the
// household's enabled_modules in GetMe.
type unitPlan struct {
	profile string
	// enabled are the components this process builds, off the ones of the profile it leaves out:
	// both in the declared order.
	enabled []string
	off     []unitOff
	on      map[string]bool
	// known are the components of the binary, those the profile leaves out included.
	known map[string]bool
	// comps are the components the plan was made of (the core's and the plugins'), which the graph
	// is built from.
	comps []component
}

// unitOff is a component of the profile the process leaves out, and why: requires is the disabled
// unit its hard dependency on disabled it ("" when LIFEHOLDER_DISABLE names it); pack is the pack
// of a pack module whose pack is not enabled (unitPlan.withPacks).
type unitOff struct {
	unit     string
	requires string
	pack     string
}

// reason is the startup report's word for it (ADR 0001 §11).
func (o unitOff) reason() string {
	switch {
	case o.pack != "":
		return "pack"
	case o.requires == "":
		return "configuration"
	}
	return "dependency"
}

// planUnits decides the units of a process: the components profile p contains, less those disable
// (LIFEHOLDER_DISABLE's value) names and, along their requires edges, every component that needs a
// disabled one. A name that is no component of the profile, a component that may not be disabled,
// or a disabled hard dependency of one stops the start with a message. Wants and uses edges are
// soft: a disabled unit leaves its consumers built, «not connected».
func planUnits(comps []component, p buildProfile, disable string) (unitPlan, error) {
	plan := unitPlan{profile: p.name, on: map[string]bool{}, known: map[string]bool{}, comps: comps}
	byName := map[string]component{}
	var inProfile []component
	for _, c := range comps {
		plan.known[c.name] = true
		if p.has(c) {
			inProfile = append(inProfile, c)
			byName[c.name] = c
		}
	}
	for _, c := range inProfile {
		for _, r := range c.requires {
			if _, ok := byName[r]; !ok {
				return unitPlan{}, fmt.Errorf("profile %s: unit %s requires %s, which the profile leaves out", p.name, c.name, r)
			}
		}
	}
	off := map[string]unitOff{}
	for _, name := range parseUnitList(disable) {
		c, ok := byName[name]
		switch {
		case !ok:
			return unitPlan{}, fmt.Errorf("%s: unknown unit %q (the units that may be disabled: %s)", disableEnv, name,
				strings.Join(optionalUnits(inProfile), ", "))
		case !c.optional:
			return unitPlan{}, fmt.Errorf("%s: unit %s may not be disabled (the units that may be: %s)", disableEnv, name,
				strings.Join(optionalUnits(inProfile), ", "))
		}
		off[name] = unitOff{unit: name}
	}
	// Along requires until nothing changes, in the declared order: the reason names the first
	// disabled requirement of the component.
	for changed := len(off) > 0; changed; {
		changed = false
		for _, c := range inProfile {
			if _, gone := off[c.name]; gone {
				continue
			}
			i := slices.IndexFunc(c.requires, func(r string) bool { _, gone := off[r]; return gone })
			if i < 0 {
				continue
			}
			if !c.optional {
				return unitPlan{}, fmt.Errorf("%s: unit %s requires %s, which is disabled, and %s may not be disabled",
					disableEnv, c.name, c.requires[i], c.name)
			}
			off[c.name] = unitOff{unit: c.name, requires: c.requires[i]}
			changed = true
		}
	}
	for _, c := range inProfile {
		if o, gone := off[c.name]; gone {
			plan.off = append(plan.off, o)
			continue
		}
		plan.enabled = append(plan.enabled, c.name)
		plan.on[c.name] = true
	}
	return plan, nil
}

// withPacks leaves out the pack modules (component.pack) whose pack pack.Startup did not enable
// (enabled: its ids), and, along their requires edges, the optional components that need one (ADR
// 0004 §6): a core installation (LIFEHOLDER_PACKS=none, or a country without a compiled pack)
// builds none of the German modules. A component that may not be disabled and requires a pack
// module whose pack is off stops the start. Wants and uses edges stay soft.
func (p unitPlan) withPacks(enabled []string) (unitPlan, error) {
	off := map[string]unitOff{}
	for _, c := range p.comps {
		if c.pack != "" && p.on[c.name] && !slices.Contains(enabled, c.pack) {
			off[c.name] = unitOff{unit: c.name, pack: c.pack}
		}
	}
	if len(off) == 0 {
		return p, nil
	}
	for changed := true; changed; {
		changed = false
		for _, c := range p.comps {
			if _, gone := off[c.name]; gone || !p.on[c.name] {
				continue
			}
			i := slices.IndexFunc(c.requires, func(r string) bool { _, gone := off[r]; return gone })
			if i < 0 {
				continue
			}
			if !c.optional {
				return unitPlan{}, fmt.Errorf("unit %s requires %s, whose pack %s is not enabled, and %s may not be left out",
					c.name, c.requires[i], off[c.requires[i]].pack, c.name)
			}
			off[c.name] = unitOff{unit: c.name, requires: c.requires[i]}
			changed = true
		}
	}
	out := p
	out.enabled, out.on, out.off = nil, map[string]bool{}, slices.Clone(p.off)
	for _, name := range p.enabled {
		if o, gone := off[name]; gone {
			out.off = append(out.off, o)
			continue
		}
		out.enabled = append(out.enabled, name)
		out.on[name] = true
	}
	return out, nil
}

// parseUnitList splits a list of unit ids at commas and white space (a carriage return of a
// manifest too); ids are lower case, so an upper-case letter is read as its lower-case one.
// Repeats count once.
func parseUnitList(v string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// optionalUnits lists the optional components, in the declared order.
func optionalUnits(comps []component) []string {
	var out []string
	for _, c := range comps {
		if c.optional {
			out = append(out, c.name)
		}
	}
	return out
}

// has reports whether the process builds unit.
func (p unitPlan) has(unit string) bool { return p.on[unit] }

// absentUnits lists the components of the binary the process does not build, sorted.
func (p unitPlan) absentUnits() []string {
	var out []string
	for u := range p.known {
		if !p.on[u] {
			out = append(out, u)
		}
	}
	slices.Sort(out)
	return out
}

// absent reports whether unit is a component of the binary the process does not build (disabled,
// or left out by the profile): what is named after it is absent with it. A name that is no
// component (the platform's actions, a proto package of its own) is not.
func (p unitPlan) absent(unit string) bool { return p.known[unit] && !p.on[unit] }

// EnabledModules implements identity.Units: the modules this process builds, sorted. One process
// serves one installation, so every household reads the same set until per-household gating (K11).
func (p unitPlan) EnabledModules(context.Context, scope.Scope) []string {
	out := slices.Clone(p.enabled)
	slices.Sort(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// graphComponents are the plan's components as the graph's: the enabled ones in the declared
// order, each with its requires, its wants among the enabled units as further requires (so they
// are built first and read in build), and its uses among the enabled units. A soft edge to a unit
// the process leaves out is dropped: the consumer's host.Use answers false.
func (p unitPlan) graphComponents(comps []component) []host.Component {
	var out []host.Component
	for _, c := range comps {
		if !p.has(c.name) {
			continue
		}
		hc := host.Component{Name: c.name, Requires: slices.Clone(c.requires),
			Build: func(h host.Host) (module.Module, error) { return c.build(h.(*hostImpl)) }}
		for _, w := range c.wants {
			if p.has(w) {
				hc.Requires = append(hc.Requires, w)
			}
		}
		for _, u := range c.uses {
			if p.has(u) {
				hc.Uses = append(hc.Uses, u)
			}
		}
		if c.bind != nil {
			hc.Bind = func(b host.Binder) error { return c.bind(b.(*hostImpl)) }
		}
		out = append(out, hc)
	}
	return out
}
