package pack

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Enabled is one enabled pack: its manifest, its validated catalogues and its contributions.
type Enabled struct {
	m             Manifest
	catalogs      *catalog.Set
	contributions map[reflect.Type]any
}

// Manifest is the pack's manifest.
func (p *Enabled) Manifest() Manifest { return p.m }

// ID is the pack's id ("de"); "" for a nil pack.
func (p *Enabled) ID() string {
	if p == nil {
		return ""
	}
	return p.m.ID
}

// Catalogs are the pack's catalogue files, decoded and validated (catalog.Docs reads a kind's).
func (p *Enabled) Catalogs() *catalog.Set { return p.catalogs }

// Contribution returns p's contribution of type T; false when p is nil or contributes none.
func Contribution[T any](p *Enabled) (T, bool) {
	var zero T
	if p == nil {
		return zero, false
	}
	v, ok := p.contributions[reflect.TypeFor[T]()]
	if !ok {
		return zero, false
	}
	return v.(T), true
}

// Set is the installation's enabled packs, at most one per country (a pack's id is its country).
type Set struct {
	packs []*Enabled
}

// Options are Enable's dependencies.
type Options struct {
	// Kinds are the declared catalogue kinds the packs' files are loaded with; nil: catalog.Kinds.
	Kinds *catalog.Registry
}

// Enable enables the packs ids of the binary's compiled packs; see Registry.Enable.
func Enable(ids []string, opts Options) (*Set, error) { return compiled.Enable(ids, opts) }

// Enable enables the packs ids of r, at the start (packs are never enabled in a running process):
// it runs each pack's Contribute, checks that every region of its manifest got a calendar, loads
// and validates its catalogues, and then registers the packs' regions with the region port and
// enables exactly their countries there (region.Enable), so that region.Default is the default
// region of the only enabled pack and a household of any other country runs on the neutral
// region. Nothing is enabled when a pack fails, and nothing is registered when a pack's
// Contribute, zones or catalogues fail (a region registration refused after another pack's went
// through leaves that one registered, not enabled). Every error names the pack ("pack de: data/
// holidays/DE-BE.yaml: entry \"neujahr\": ..."). An empty ids enables none: the core profile.
func (r *Registry) Enable(ids []string, opts Options) (*Set, error) {
	kinds := opts.Kinds
	if kinds == nil {
		kinds = catalog.Kinds
	}
	s := &Set{}
	var countries []region.Country
	var errs []error
	var seen []string
	for _, id := range ids {
		if slices.Contains(seen, id) {
			continue
		}
		seen = append(seen, id)
		p, ok := r.Lookup(id)
		if !ok {
			errs = append(errs, fmt.Errorf("pack %s is not compiled into this binary (compiled: %v)", id, r.ids()))
			continue
		}
		e, c, err := enableOne(p, kinds)
		if err != nil {
			errs = append(errs, fmt.Errorf("pack %s: %w", id, err))
			continue
		}
		s.packs = append(s.packs, e)
		countries = append(countries, c)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	codes := make([]string, len(countries))
	for i, c := range countries {
		if err := region.RegisterCountry(c); err != nil {
			return nil, fmt.Errorf("pack %s: regions: %w", s.packs[i].m.ID, err)
		}
		codes[i] = c.Code
	}
	if err := region.Enable(codes...); err != nil {
		return nil, err
	}
	return s, nil
}

// enableOne runs one pack's Contribute and validates what it contributed.
func enableOne(p Pack, kinds *catalog.Registry) (e *Enabled, c region.Country, err error) {
	m := p.Manifest()
	reg := newRegistrar(m)
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("Contribute panicked: %v", v)
		}
	}()
	if err := p.Contribute(reg); err != nil {
		return nil, c, fmt.Errorf("contribute: %w", err)
	}
	reg.closed = true
	if err := errors.Join(reg.errs...); err != nil {
		return nil, c, err
	}
	if c, err = reg.country(); err != nil {
		return nil, c, err
	}
	if err := checkZones(m, c); err != nil {
		return nil, c, err
	}
	e = &Enabled{m: m, contributions: reg.contributions}
	var set *catalog.Set
	for _, fsys := range reg.catalogs {
		loaded, err := kinds.Load(fsys, "data/")
		if err != nil {
			return nil, c, err
		}
		set = set.Merge(loaded)
	}
	e.catalogs = set
	return e, c, nil
}

// IDs lists the enabled packs' ids, in the order they were enabled.
func (s *Set) IDs() []string {
	if s == nil {
		return []string{}
	}
	out := make([]string, len(s.packs))
	for i, p := range s.packs {
		out[i] = p.m.ID
	}
	return out
}

// Packs lists the enabled packs.
func (s *Set) Packs() []*Enabled {
	if s == nil {
		return nil
	}
	return slices.Clone(s.packs)
}

// Pack returns the enabled pack id.
func (s *Set) Pack(id string) (*Enabled, bool) {
	if s == nil {
		return nil, false
	}
	i := slices.IndexFunc(s.packs, func(p *Enabled) bool { return p.m.ID == id })
	if i < 0 {
		return nil, false
	}
	return s.packs[i], true
}

// ForCountry returns the enabled pack of country (ISO 3166-1 alpha-2).
func (s *Set) ForCountry(country string) (*Enabled, bool) {
	if s == nil {
		return nil, false
	}
	i := slices.IndexFunc(s.packs, func(p *Enabled) bool { return p.m.Country == country })
	if i < 0 {
		return nil, false
	}
	return s.packs[i], true
}

// Only returns the only enabled pack; false with none or several.
func (s *Set) Only() (*Enabled, bool) {
	if s == nil || len(s.packs) != 1 {
		return nil, false
	}
	return s.packs[0], true
}

// Defaults are the installation's defaults for a household without settings of its own: those of
// the only enabled pack, NeutralDefaults with none or several. HOUSEHOLD_TZ's default is its
// TimeZone (ADR 0005 §3 R-4a: an installation of another country is right without configuration).
func (s *Set) Defaults() Defaults {
	if p, ok := s.Only(); ok {
		return p.m.Defaults
	}
	return NeutralDefaults()
}

// Languages are the languages of each enabled pack, primary first (identity's PackLanguages,
// ADR 0009 §1: a household's default content languages start with its packs').
func (s *Set) Languages() map[string][]string {
	out := map[string][]string{}
	for _, p := range s.Packs() {
		out[p.m.ID] = slices.Clone(p.m.Languages)
	}
	return out
}

// checkZones loads the pack's default zone and asks each region's calendar for its zone, which a
// catalogue calendar loads on first use (and panics on when it cannot): a zone this binary does not
// know stops the start here, naming the region, instead of at the first deadline.
func checkZones(m Manifest, c region.Country) (err error) {
	if _, err := time.LoadLocation(m.Defaults.TimeZone); err != nil {
		return fmt.Errorf("default time zone %q: %w", m.Defaults.TimeZone, err)
	}
	for _, r := range c.Regions {
		func() {
			defer func() {
				if v := recover(); v != nil {
					err = errors.Join(err, fmt.Errorf("region %s: %v", r.Code, v))
				}
			}()
			r.Calendar.Location()
		}()
	}
	return err
}
