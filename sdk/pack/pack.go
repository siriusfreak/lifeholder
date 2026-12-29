package pack

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Pack is a country pack (ADR 0004 §1): a unit that bundles what one country contributes. It
// registers itself from its package's init (Register).
type Pack interface {
	Manifest() Manifest
	// Contribute hands the pack's regions, catalogues and contributions to the registrar. It runs
	// once, when the pack is enabled at the start; an error stops the start.
	Contribute(r *Registrar) error
}

// Manifest describes a pack. Its YAML form is the pack's lifeholder.unit.yaml (ADR 0001 §2); until
// the generator of F7 derives the Go manifest from that file, the Go manifest is the source and the
// pack's test keeps the two equal.
type Manifest struct {
	// ID is the lower-case ISO 3166-1 alpha-2 code of the country ("de", "nl"): the unit id, and the
	// namespace of the pack's values ("de:R010", "nl:zorgkosten").
	ID string
	// Country is the ISO 3166-1 alpha-2 code ("DE").
	Country string
	// Version is the pack's code version; catalogues carry their own data versions.
	Version string
	// Regions are the country's regions (ISO 3166-2: DE-BE, DE-BY, ...), sorted by code; a country
	// without regions has one, its own code ("NL").
	Regions []Region
	// Defaults are what a household of the country starts with.
	Defaults Defaults
	// Languages are the country's languages, primary first (DE [de], NL [nl], BE [nl fr de]): they
	// drive wordlists, full-text search and prompts.
	Languages []string
	// LegalTerms is the language legal terms stay in, in every UI locale (a glossary explains them).
	LegalTerms string
	// Disclaimer is the text key of the country's disclaimer, shown on every page that gives
	// legal or tax advice for it (ADR 0004 §10).
	Disclaimer string
}

// Region is one region of a pack's country.
type Region struct {
	Code string // ISO 3166-2 ("DE-BE"), or the country code for a country without regions
	Name string // in the region's legal language ("Berlin")
}

// Defaults are a pack's settings for a household of its country that has none of its own.
type Defaults struct {
	Region        string // one of Manifest.Regions
	TimeZone      string // IANA ("Europe/Berlin")
	Currency      string // ISO 4217 ("EUR")
	Locale        string // BCP 47 interface language of the country ("de")
	AddressFormat string // key of the postal address layout ("de": street, postal code and place)
	FTSLanguage   string // language code of full-text search for the country's records ("de")
}

// NeutralDefaults are the settings of an installation without an enabled pack (the core profile):
// the neutral region, UTC, the reference language.
func NeutralDefaults() Defaults {
	return Defaults{Region: "NEUTRAL", TimeZone: "UTC", Locale: string(i18n.Reference)}
}

var (
	reID      = regexp.MustCompile(`^[a-z]{2}$`)
	reCountry = regexp.MustCompile(`^[A-Z]{2}$`)
	reRegion  = regexp.MustCompile(`^[A-Z]{2}(-[A-Z0-9]{1,3})?$`)
	reCcy     = regexp.MustCompile(`^[A-Z]{3}$`)
	reFormat  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

// Check reports what is wrong with the manifest.
func (m Manifest) Check() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !reID.MatchString(m.ID) {
		add("id %q is not a lower-case ISO 3166-1 alpha-2 code", m.ID)
	}
	if !reCountry.MatchString(m.Country) || strings.ToLower(m.Country) != m.ID {
		add("country %q is not the upper-case form of the id %q", m.Country, m.ID)
	}
	if m.Version == "" {
		add("version is empty")
	}
	if len(m.Regions) == 0 {
		add("no regions (a country without regions lists its own code)")
	}
	for i, r := range m.Regions {
		switch {
		case !reRegion.MatchString(r.Code) || (r.Code != m.Country && !strings.HasPrefix(r.Code, m.Country+"-")):
			add("region %q is not an ISO 3166 code of %s", r.Code, m.Country)
		case r.Name == "":
			add("region %s has no name", r.Code)
		case i > 0 && m.Regions[i-1].Code >= r.Code:
			add("regions are not sorted by code without repeats (%s after %s)", r.Code, m.Regions[i-1].Code)
		}
	}
	d := m.Defaults
	if !slices.ContainsFunc(m.Regions, func(r Region) bool { return r.Code == d.Region }) {
		add("default region %q is not one of the regions", d.Region)
	}
	// Only the name: Register runs in a package initialiser, possibly before time/tzdata registers
	// the embedded zone database. Enable loads the zone.
	if d.TimeZone == "" || d.TimeZone == "Local" {
		add("default time zone %q is not an IANA zone name", d.TimeZone)
	}
	if !reCcy.MatchString(d.Currency) {
		add("default currency %q is not ISO 4217", d.Currency)
	}
	if _, err := i18n.Parse(d.Locale); err != nil {
		add("default locale %q: %v", d.Locale, err)
	}
	if !reFormat.MatchString(d.AddressFormat) {
		add("address format %q is not a key", d.AddressFormat)
	}
	if _, err := i18n.ParseLanguage(d.FTSLanguage); err != nil {
		add("full-text search language %q: %v", d.FTSLanguage, err)
	}
	if len(m.Languages) == 0 {
		add("no languages")
	}
	for _, l := range m.Languages {
		if v, err := i18n.ParseLanguage(l); err != nil || string(v) != l {
			add("language %q is not a canonical language code", l)
		}
	}
	if v, err := i18n.ParseLanguage(m.LegalTerms); err != nil || string(v) != m.LegalTerms {
		add("legal terms language %q is not a canonical language code", m.LegalTerms)
	}
	if m.Disclaimer == "" {
		add("no disclaimer text key")
	}
	return errors.Join(errs...)
}

// RegionCodes lists the codes of the manifest's regions.
func (m Manifest) RegionCodes() []string {
	out := make([]string, len(m.Regions))
	for i, r := range m.Regions {
		out[i] = r.Code
	}
	return out
}

// Registry holds the compiled packs. The binary uses the package-level functions, which work on
// one registry filled from the packs' init; tests build their own with NewRegistry.
type Registry struct {
	mu    sync.RWMutex
	packs map[string]Pack
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{packs: map[string]Pack{}} }

var compiled = NewRegistry()

// Register adds a compiled pack (from its package's init). It panics on a manifest that fails
// Check, or on a second pack with the same id: a mistake in the build must stop the binary.
func Register(p Pack) { compiled.Register(p) }

// Compiled lists the manifests of the packs this binary was built with, by id.
func Compiled() []Manifest { return compiled.Compiled() }

// Lookup returns the compiled pack id.
func Lookup(id string) (Pack, bool) { return compiled.Lookup(id) }

// Register adds a pack to r; see the package-level Register.
func (r *Registry) Register(p Pack) {
	m := p.Manifest()
	if err := m.Check(); err != nil {
		panic(fmt.Sprintf("pack.Register: pack %q: %v", m.ID, err))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.packs[m.ID]; dup {
		panic("pack.Register: pack " + m.ID + " registered twice")
	}
	r.packs[m.ID] = p
}

// Compiled lists the manifests of r's packs, by id.
func (r *Registry) Compiled() []Manifest {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Manifest, 0, len(r.packs))
	for _, p := range r.packs {
		out = append(out, p.Manifest())
	}
	slices.SortFunc(out, func(a, b Manifest) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// Lookup returns r's pack id.
func (r *Registry) Lookup(id string) (Pack, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.packs[id]
	return p, ok
}

// ids lists r's pack ids, sorted.
func (r *Registry) ids() []string {
	ms := r.Compiled()
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}
