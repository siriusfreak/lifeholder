package i18n

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// DefaultMinCoverage is the share of the interface messages a locale needs before members may
// choose it (ADR 0009 §1).
const DefaultMinCoverage = 0.8

// Config narrows the registry: the installation's settings.
type Config struct {
	// Locales (LIFEHOLDER_LOCALES) are the only locales members may choose, besides en; empty is
	// every locale with enough coverage.
	Locales []Locale
	// MinCoverage (LIFEHOLDER_LOCALE_COVERAGE, in percent there) is the share of the interface
	// messages a locale needs, 0 < MinCoverage <= 1; 0 is DefaultMinCoverage.
	MinCoverage float64
}

// LoadConfig reads LIFEHOLDER_LOCALES (locales separated by commas or spaces) and
// LIFEHOLDER_LOCALE_COVERAGE (a percentage, default 80). A value that is not a locale or a
// percentage stops the start with its name.
func LoadConfig(getenv func(string) string) (Config, error) {
	var c Config
	for _, f := range strings.FieldsFunc(getenv("LIFEHOLDER_LOCALES"), func(r rune) bool { return r == ',' || r == ' ' }) {
		l, err := Parse(f)
		if err != nil {
			return Config{}, fmt.Errorf("LIFEHOLDER_LOCALES: %w", err)
		}
		if !slices.Contains(c.Locales, l) {
			c.Locales = append(c.Locales, l)
		}
	}
	if v := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(getenv("LIFEHOLDER_LOCALE_COVERAGE")), "%")); v != "" {
		p, err := strconv.ParseFloat(v, 64)
		if err != nil || p <= 0 || p > 100 {
			return Config{}, fmt.Errorf("LIFEHOLDER_LOCALE_COVERAGE: %q must be a percentage above 0 and at most 100", v)
		}
		c.MinCoverage = p / 100
	}
	return c, nil
}

// Registry holds the catalogues of a build and says which locales the installation offers. Safe
// for concurrent use.
type Registry struct {
	mu         sync.RWMutex
	cfg        Config
	catalogues map[string]*Catalogue
}

// NewRegistry returns an empty registry with cfg (unchecked; Configure checks).
func NewRegistry(cfg Config) *Registry {
	return &Registry{cfg: cfg, catalogues: map[string]*Catalogue{}}
}

var defaultRegistry = NewRegistry(Config{})

// Default is the process's registry: the catalogues the units register at package init, and the
// installation's Config once the composition root applies it.
func Default() *Registry { return defaultRegistry }

// Configure applies the installation's settings. A narrowing locale without interface texts is an
// error: it names a language this build cannot show.
func (r *Registry) Configure(cfg Config) error {
	if cfg.MinCoverage < 0 || cfg.MinCoverage > 1 {
		return fmt.Errorf("i18n: minimum coverage %v must be between 0 and 1", cfg.MinCoverage)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	known := r.interfaceLocalesLocked()
	for _, l := range cfg.Locales {
		if l != Reference && !slices.Contains(known, l) {
			return fmt.Errorf("LIFEHOLDER_LOCALES: no texts in %q in this build (it has %s)", l, joinLocales(known))
		}
	}
	r.cfg = cfg
	return nil
}

// MinCoverage is the coverage a locale needs (Config.MinCoverage or the default).
func (r *Registry) MinCoverage() float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cfg.MinCoverage > 0 {
		return r.cfg.MinCoverage
	}
	return DefaultMinCoverage
}

// Register adds a unit's catalogue. A unit registers once; a message without en, a malformed key
// or locale, or a plural message without #other is an error.
func (r *Registry) Register(unit string, kind Kind, m Messages) (*Catalogue, error) {
	c, err := newCatalogue(unit, kind, m, r)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.catalogues[unit]; ok {
		return nil, fmt.Errorf("i18n: unit %q registered twice", unit)
	}
	r.catalogues[unit] = c
	return c, nil
}

// Register adds a unit's interface catalogue to Default; it panics on an error (a package-level
// var of the unit, so a broken catalogue fails every test of the unit).
func Register(unit string, m Messages) *Catalogue { return mustRegister(unit, Interface, m) }

// RegisterDocument adds a unit's document catalogue (texts for a third party) to Default; it panics
// on an error.
func RegisterDocument(unit string, m Messages) *Catalogue { return mustRegister(unit, Document, m) }

func mustRegister(unit string, kind Kind, m Messages) *Catalogue {
	c, err := Default().Register(unit, kind, m)
	if err != nil {
		panic(err)
	}
	return c
}

// Catalogue returns a registered catalogue by unit.
func (r *Registry) Catalogue(unit string) (*Catalogue, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.catalogues[unit]
	return c, ok
}

// Catalogues are the registered catalogues, by unit.
func (r *Registry) Catalogues() []*Catalogue {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Catalogue, 0, len(r.catalogues))
	for _, c := range r.catalogues {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b *Catalogue) int { return strings.Compare(a.unit, b.unit) })
	return out
}

// Coverage is the share of all interface messages (every interface catalogue together) that have a
// text in loc itself.
func (r *Registry) Coverage(loc Locale) float64 {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.coverageLocked(loc)
}

func (r *Registry) coverageLocked(loc Locale) float64 {
	total, have := 0, 0
	for _, c := range r.catalogues {
		if c.kind != Interface {
			continue
		}
		c.mu.RLock()
		for _, k := range c.keys {
			total++
			if c.has(k, loc) {
				have++
			}
		}
		c.mu.RUnlock()
	}
	if total == 0 {
		return 1
	}
	return float64(have) / float64(total)
}

func (r *Registry) interfaceLocalesLocked() []Locale {
	seen := map[Locale]bool{Reference: true}
	for _, c := range r.catalogues {
		if c.kind == Interface {
			for _, l := range c.locales() {
				seen[l] = true
			}
		}
	}
	out := make([]Locale, 0, len(seen))
	for l := range seen {
		out = append(out, l)
	}
	return sortReferenceFirst(out)
}

// Locales are the locales members may choose (users.locale, households.locale_default): en, and
// every locale whose interface texts reach the minimum coverage, narrowed by Config.Locales. en
// comes first, the rest sorted.
func (r *Registry) Locales() []Locale {
	r.mu.RLock()
	defer r.mu.RUnlock()
	min := DefaultMinCoverage
	if r.cfg.MinCoverage > 0 {
		min = r.cfg.MinCoverage
	}
	var out []Locale
	for _, l := range r.interfaceLocalesLocked() {
		if l != Reference && r.coverageLocked(l) < min {
			continue
		}
		if l != Reference && len(r.cfg.Locales) > 0 && !slices.Contains(r.cfg.Locales, l) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// Supports reports whether members may choose loc (Locales contains it).
func (r *Registry) Supports(loc Locale) bool { return slices.Contains(r.Locales(), loc) }

// Resolve returns the first locale of Chain(locales...) members may choose: the user's locale, its
// language, the household's locale_default, en.
func (r *Registry) Resolve(locales ...Locale) Locale {
	supported := r.Locales()
	for _, l := range Chain(locales...) {
		if slices.Contains(supported, l) {
			return l
		}
	}
	return Reference
}

// sortReferenceFirst sorts ls with en first.
func sortReferenceFirst(ls []Locale) []Locale {
	slices.SortFunc(ls, func(a, b Locale) int {
		switch {
		case a == b:
			return 0
		case a == Reference:
			return -1
		case b == Reference:
			return 1
		}
		return strings.Compare(string(a), string(b))
	})
	return ls
}

func joinLocales(ls []Locale) string {
	s := make([]string, len(ls))
	for i, l := range ls {
		s[i] = string(l)
	}
	return strings.Join(s, ", ")
}
