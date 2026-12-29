package region

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Country is what an implementation registers for one country: its regions and the region of a
// household that has the country but no region of its own.
type Country struct {
	Code    string // ISO 3166-1 alpha-2
	Default string // code of one of Regions
	Regions []Region
}

var registry struct {
	sync.RWMutex
	countries map[string]Country
	regions   map[string]Region
	// enabled are the countries of the installation's enabled packs (Enable); nil: every
	// registered country, until a pack registry enables some (tests, tools).
	enabled map[string]bool
}

// Register adds a country's regions. It panics when the country is malformed, when a region code
// is registered twice, or when the country is registered again with other regions, like
// database/sql.Register: registration happens when the program starts (an implementation's init,
// the pack registry), where a mistake must stop the binary. Registering a country again with the
// same regions (the same calendars and rules) changes nothing, so a pack's regions may arrive both
// from a deprecated init and from the pack.
func Register(c Country) {
	if err := RegisterCountry(c); err != nil {
		panic("region.Register: " + err.Error())
	}
}

// RegisterCountry is Register returning its error instead of panicking (the pack registry).
func RegisterCountry(c Country) error {
	if err := c.check(); err != nil {
		return err
	}
	registry.Lock()
	defer registry.Unlock()
	if registry.countries == nil {
		registry.countries, registry.regions = map[string]Country{}, map[string]Region{}
	}
	if old, dup := registry.countries[c.Code]; dup {
		if sameCountry(old, c) {
			return nil
		}
		return fmt.Errorf("country %s registered twice, with other regions, names, calendars or rules", c.Code)
	}
	for _, r := range c.Regions {
		if _, dup := registry.regions[r.Code]; dup {
			return fmt.Errorf("region %s registered twice", r.Code)
		}
	}
	c.Regions = slices.Clone(c.Regions)
	registry.countries[c.Code] = c
	for _, r := range c.Regions {
		registry.regions[r.Code] = r
	}
	return nil
}

// sameCountry reports whether b registers exactly what a did: the same default and regions, with
// the same calendar and rules values.
func sameCountry(a, b Country) bool {
	if a.Code != b.Code || a.Default != b.Default || len(a.Regions) != len(b.Regions) {
		return false
	}
	for i, r := range a.Regions {
		o := b.Regions[i]
		if r.Code != o.Code || r.Country != o.Country || r.Name != o.Name || !same(r.Calendar, o.Calendar) || !same(r.Rules, o.Rules) {
			return false
		}
	}
	return true
}

// same compares two interface values, false for values of a type that cannot be compared.
func same(a, b any) (eq bool) {
	defer func() {
		if recover() != nil {
			eq = false
		}
	}()
	return a == b
}

// Enable makes countries the installation's enabled countries: the countries of the enabled packs
// (ADR 0004 §4, the pack registry calls it once at the start). From then on Lookup,
// CountryDefault, Countries, Codes and Default answer only for them, so a household whose country
// has no enabled pack gets the neutral region, and Default is the default region of the only
// enabled country. No countries: none is enabled (an installation without packs). Every country
// must be registered.
func Enable(countries ...string) error {
	registry.Lock()
	defer registry.Unlock()
	enabled := map[string]bool{}
	for _, c := range countries {
		if _, ok := registry.countries[c]; !ok {
			return fmt.Errorf("region.Enable: country %q has no registered regions", c)
		}
		enabled[c] = true
	}
	registry.enabled = enabled
	return nil
}

// EnableAll undoes Enable: every registered country counts as enabled again (tests).
func EnableAll() {
	registry.Lock()
	defer registry.Unlock()
	registry.enabled = nil
}

// Registered lists every registered country code, enabled or not, sorted.
func Registered() []string {
	registry.RLock()
	defer registry.RUnlock()
	out := make([]string, 0, len(registry.countries))
	for c := range registry.countries {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// isEnabled reports whether country is enabled; the caller holds the lock.
func isEnabled(country string) bool {
	return registry.enabled == nil || registry.enabled[country]
}

func (c Country) check() error {
	if !reCountry.MatchString(c.Code) {
		return fmt.Errorf("country code %q is not ISO 3166-1 alpha-2", c.Code)
	}
	hasDefault := false
	seen := map[string]bool{}
	for _, r := range c.Regions {
		switch {
		case r.Code == NeutralCode || !reRegion.MatchString(r.Code):
			return fmt.Errorf("region code %q is not ISO 3166", r.Code)
		case r.Country != c.Code || (r.Code != c.Code && !strings.HasPrefix(r.Code, c.Code+"-")):
			return fmt.Errorf("region %s is not in country %s", r.Code, c.Code)
		case r.Calendar == nil || r.Rules == nil:
			return fmt.Errorf("region %s has no calendar or no rules", r.Code)
		case r.Calendar.Code() != r.Code:
			return fmt.Errorf("region %s has the calendar of %s", r.Code, r.Calendar.Code())
		case seen[r.Code]:
			return fmt.Errorf("region %s is listed twice", r.Code)
		}
		seen[r.Code] = true
		hasDefault = hasDefault || r.Code == c.Default
	}
	if !hasDefault {
		return fmt.Errorf("country %s: default region %q is not one of its regions", c.Code, c.Default)
	}
	return nil
}

// Lookup returns the region of code: a registered one, or the neutral region for "NEUTRAL".
func Lookup(code string) (Region, bool) {
	if code == NeutralCode {
		return Neutral(), true
	}
	registry.RLock()
	defer registry.RUnlock()
	r, ok := registry.regions[code]
	if !ok || !isEnabled(r.Country) {
		return Region{}, false
	}
	return r, true
}

// CountryDefault returns the region of a household with country and no region of its own.
func CountryDefault(country string) (Region, bool) {
	registry.RLock()
	defer registry.RUnlock()
	c, ok := registry.countries[country]
	if !ok || !isEnabled(country) {
		return Region{}, false
	}
	return registry.regions[c.Default], true
}

// Countries lists the enabled registered country codes, sorted.
func Countries() []string {
	registry.RLock()
	defer registry.RUnlock()
	out := make([]string, 0, len(registry.countries))
	for c := range registry.countries {
		if isEnabled(c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// Codes lists the region codes of the enabled countries, sorted (without NEUTRAL).
func Codes() []string {
	registry.RLock()
	defer registry.RUnlock()
	out := make([]string, 0, len(registry.regions))
	for c, r := range registry.regions {
		if isEnabled(r.Country) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// Default returns the installation's default region: the default region of the only enabled
// country, or the neutral region when none or several are enabled. The pack registry enables the
// countries of the enabled packs (Enable, LIFEHOLDER_PACKS, ADR 0004 §4), so this is the default of
// the only enabled pack: DE-BE for a German installation, the calendar every installation had
// before regions (ADR 0005 §2). Before Enable every registered country counts, which is the German
// one in every binary today. HOUSEHOLD_REGION and the household's own setting win over it.
func Default() Region {
	registry.RLock()
	defer registry.RUnlock()
	var only *Country
	for code, c := range registry.countries {
		if !isEnabled(code) {
			continue
		}
		if only != nil {
			return Neutral()
		}
		only = &c
	}
	if only == nil {
		return Neutral()
	}
	return registry.regions[only.Default]
}
