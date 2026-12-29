package plugin

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// FileName is the manifest's file in a unit's folder (ADR 0001 §2).
const FileName = "lifeholder.unit.yaml"

// Kind is what a unit is (ADR 0001 §1).
type Kind string

const (
	KindModule Kind = "module"
	KindPack   Kind = "pack"
	KindPlugin Kind = "plugin"
)

// Activation says when a unit that is compiled in runs (ADR 0001 §2-3).
type Activation string

const (
	// ActivationAlways builds the unit whenever it is enabled; ErrNotConfigured from its Build
	// stops the start.
	ActivationAlways Activation = "always"
	// ActivationWhenConfigured builds it only when its required configuration is there: without
	// it, or when Build answers ErrNotConfigured, the unit is "not configured" and the start goes on.
	ActivationWhenConfigured Activation = "when_configured"
)

// Manifest is a unit's lifeholder.unit.yaml (ADR 0001 §2), the same schema for packs and plugins.
// lhgen unit generates its Go value (unit_gen.go) from the file, so the two never differ; the host
// compares it with what the unit implements at startup (CheckCapabilities).
type Manifest struct {
	ID      string `yaml:"id"`
	Kind    Kind   `yaml:"kind"`
	Version string `yaml:"version"`
	// SDK is the range of sdk/ versions the unit was built against (">=0.1 <0.2"; v0 may break
	// between minors, owner decision 9).
	SDK     string            `yaml:"sdk,omitempty"`
	Title   map[string]string `yaml:"title"`
	Licence string            `yaml:"licence"`
	// Countries are the ISO 3166-1 alpha-2 codes the unit applies to; empty means everywhere.
	Countries []string `yaml:"countries,omitempty"`
	// Requires are hard dependencies: if one is absent or disabled, this unit is disabled with a
	// reason (planUnits).
	Requires []Requirement `yaml:"requires,omitempty"`
	// Consumes are the ports the unit Require()s ("finance.Accounts"); Provides the ports it
	// publishes. They are documentation and order nothing beyond Requires.
	Consumes []string `yaml:"consumes,omitempty"`
	Provides []string `yaml:"provides,omitempty"`
	// Activation defaults to always.
	Activation Activation  `yaml:"activation,omitempty"`
	Config     []ConfigKey `yaml:"config,omitempty"`
	// Capabilities are what the unit implements; CheckCapabilities compares them with its module.
	Capabilities []Capability `yaml:"capabilities,omitempty"`
	// Vocabulary are the keys the unit adds to open value sets (ADR 0002), set → keys.
	Vocabulary map[string][]string `yaml:"vocabulary,omitempty"`
	// SystemFanout is the reason the unit needs the system role (AsSystem, BYPASSRLS) for a
	// fan-out over the members (ADR 0001 §7); empty refuses Host.DB() to the unit.
	SystemFanout string `yaml:"system_fanout,omitempty"`
	// Egress are the hosts the unit's HTTP clients may dial ("api.example.com", "*.example.com").
	Egress []string `yaml:"egress,omitempty"`
	// Migrations is the folder of the unit's own ledger (ADR 0003), Owns the tables it creates.
	Migrations string   `yaml:"migrations,omitempty"`
	Owns       []string `yaml:"owns,omitempty"`
	// Export says how the unit's tables with owner_id reach a member's export (ADR 0001 §7): each
	// owned table is in Tables (an export.Part the unit contributes writes it) or in Derived (its
	// rows are derived from records exported elsewhere).
	Export  Export   `yaml:"export,omitempty"`
	Proto   string   `yaml:"proto,omitempty"`
	Web     string   `yaml:"web,omitempty"`
	Locales []string `yaml:"locales,omitempty"`

	// The pack's fields (kind: pack, ADR 0004 §1).
	Country    string        `yaml:"country,omitempty"`
	Regions    []pack.Region `yaml:"regions,omitempty"`
	Defaults   *PackDefaults `yaml:"defaults,omitempty"`
	Languages  []string      `yaml:"languages,omitempty"`
	LegalTerms string        `yaml:"legal_terms,omitempty"`
	Disclaimer string        `yaml:"disclaimer,omitempty"`
	Catalogs   string        `yaml:"catalogs,omitempty"`
}

// Requirement is a hard dependency on another unit.
type Requirement struct {
	Unit string `yaml:"unit"`
}

// ConfigKey is one configuration name the unit reads. Host.Config answers only declared keys;
// Aliases are older names that keep working (read when the key itself is unset).
type ConfigKey struct {
	Key      string   `yaml:"key"`
	Type     string   `yaml:"type"`
	Required bool     `yaml:"required,omitempty"`
	Secret   bool     `yaml:"secret,omitempty"`
	Default  string   `yaml:"default,omitempty"`
	Doc      string   `yaml:"doc,omitempty"`
	Aliases  []string `yaml:"aliases,omitempty"`
}

// Export is the manifest's export declaration.
type Export struct {
	Tables  []string `yaml:"tables,omitempty"`
	Derived []string `yaml:"derived,omitempty"`
}

// PackDefaults are a pack's defaults in the file's spelling (pack.Defaults).
type PackDefaults struct {
	Region        string `yaml:"region"`
	TimeZone      string `yaml:"timezone"`
	Currency      string `yaml:"currency"`
	Locale        string `yaml:"locale"`
	AddressFormat string `yaml:"address_format"`
	FTSLanguage   string `yaml:"fts_language"`
}

// ConfigTypes are the types a config key may have.
var ConfigTypes = []string{"string", "int", "bool", "duration", "url", "file", "list"}

var (
	reUnitID    = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	reConfigKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	reCountry   = regexp.MustCompile(`^[A-Z]{2}$`)
	reTable     = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	rePort      = regexp.MustCompile(`^[a-z][a-z0-9]*\.[A-Z][A-Za-z0-9]*$`)
	reHost      = regexp.MustCompile(`^(\*\.)?([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,63}$`)
	reVersion   = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
)

// Parse reads a manifest file strictly (an unknown field is an error) and checks it.
func Parse(b []byte) (Manifest, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("%s: %w", FileName, err)
	}
	if m.Activation == "" {
		m.Activation = ActivationAlways
	}
	if err := m.Check(); err != nil {
		return Manifest{}, fmt.Errorf("%s of %s: %w", FileName, m.ID, err)
	}
	return m, nil
}

// Check reports what is wrong with the manifest.
func (m Manifest) Check() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if !reUnitID.MatchString(m.ID) {
		add("id %q does not match %s", m.ID, reUnitID)
	}
	switch m.Kind {
	case KindPlugin, KindPack:
	case KindModule:
		add("kind module: core modules are described by their component in the composition root (ADR 0001 §2)")
	default:
		add("kind %q is not pack or plugin", m.Kind)
	}
	if !reVersion.MatchString(m.Version) {
		add("version %q is not a semantic version", m.Version)
	}
	if m.Title["en"] == "" {
		add("title has no en entry")
	}
	if m.Licence == "" {
		add("no licence")
	}
	for _, c := range m.Countries {
		if !reCountry.MatchString(c) {
			add("country %q is not an upper-case ISO 3166-1 alpha-2 code", c)
		}
	}
	seen := map[string]bool{}
	for _, r := range m.Requires {
		if !reUnitID.MatchString(r.Unit) || r.Unit == m.ID || seen[r.Unit] {
			add("requires %q: not a unit id, the unit itself or named twice", r.Unit)
		}
		seen[r.Unit] = true
	}
	for _, p := range slices.Concat(m.Consumes, m.Provides) {
		if !rePort.MatchString(p) {
			add("port %q is not <unit>.<Type>", p)
		}
	}
	switch m.Activation {
	case "", ActivationAlways, ActivationWhenConfigured:
	default:
		add("activation %q is not always or when_configured", m.Activation)
	}
	keys := map[string]bool{}
	for _, c := range m.Config {
		for _, k := range append([]string{c.Key}, c.Aliases...) {
			if !reConfigKey.MatchString(k) || keys[k] {
				add("config key %q: not an upper-case name or declared twice", k)
			}
			keys[k] = true
		}
		if !slices.Contains(ConfigTypes, c.Type) {
			add("config key %s: type %q is not one of %s", c.Key, c.Type, strings.Join(ConfigTypes, ", "))
		}
		if c.Secret && c.Default != "" {
			add("config key %s: a secret has no default", c.Key)
		}
		if c.Required && c.Default != "" {
			add("config key %s: required with a default", c.Key)
		}
	}
	caps := map[Capability]bool{}
	for _, c := range m.Capabilities {
		if !slices.Contains(Capabilities, c) || caps[c] {
			add("capability %q: unknown or declared twice (known: %s)", c, joinCaps(Capabilities))
		}
		caps[c] = true
	}
	if (m.Migrations != "") != caps[CapMigrations] {
		add("migrations %q and the capability %s go together", m.Migrations, CapMigrations)
	}
	if (len(m.Vocabulary) > 0) && !caps[CapVocabulary] {
		add("vocabulary keys without the capability %s", CapVocabulary)
	}
	for set, vals := range m.Vocabulary {
		if set == "" || len(vals) == 0 {
			add("vocabulary set %q has no keys", set)
		}
	}
	if m.SystemFanout != "" && len(strings.Fields(m.SystemFanout)) < 3 {
		add("system_fanout %q: say why the unit needs the system role", m.SystemFanout)
	}
	for _, h := range m.Egress {
		if !reHost.MatchString(h) {
			add("egress %q is not a host name (or *.domain)", h)
		}
	}
	owned := map[string]bool{}
	for _, t := range m.Owns {
		if !reTable.MatchString(t) || owned[t] {
			add("owns %q: not a table name or named twice", t)
		}
		if m.Kind == KindPlugin && !strings.HasPrefix(t, m.ID+"_") {
			add("owns %q: a plugin's tables start with %s_ (ADR 0003 §3)", t, m.ID)
		}
		owned[t] = true
	}
	if len(m.Owns) > 0 && m.Migrations == "" {
		add("owns tables without migrations")
	}
	for _, t := range slices.Concat(m.Export.Tables, m.Export.Derived) {
		if !owned[t] {
			add("export names %q, which the unit does not own", t)
		}
	}
	if len(m.Export.Tables) > 0 && !caps[CapExport] {
		add("export tables without the capability %s", CapExport)
	}
	for _, l := range m.Locales {
		if !regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]+)*$`).MatchString(l) {
			add("locale %q is not a language tag", l)
		}
	}
	if m.Kind == KindPack {
		if _, err := m.PackManifest(); err != nil {
			add("%v", err)
		}
	} else if m.Country != "" || len(m.Regions) > 0 || m.Defaults != nil || len(m.Languages) > 0 || m.LegalTerms != "" ||
		m.Disclaimer != "" || m.Catalogs != "" {
		add("the pack fields (country, regions, defaults, languages, legal_terms, disclaimer, catalogs) are for packs")
	}
	return errors.Join(errs...)
}

// PackManifest is a pack's manifest as the pack registry reads it (pack.Manifest), checked.
func (m Manifest) PackManifest() (pack.Manifest, error) {
	if m.Kind != KindPack {
		return pack.Manifest{}, fmt.Errorf("unit %s is a %s, not a pack", m.ID, m.Kind)
	}
	var d PackDefaults
	if m.Defaults != nil {
		d = *m.Defaults
	}
	pm := pack.Manifest{ID: m.ID, Country: m.Country, Version: m.Version, Regions: m.Regions,
		Defaults: pack.Defaults{Region: d.Region, TimeZone: d.TimeZone, Currency: d.Currency, Locale: d.Locale,
			AddressFormat: d.AddressFormat, FTSLanguage: d.FTSLanguage},
		Languages: m.Languages, LegalTerms: m.LegalTerms, Disclaimer: m.Disclaimer}
	if err := pm.Check(); err != nil {
		return pack.Manifest{}, fmt.Errorf("pack fields: %w", err)
	}
	return pm, nil
}

// Has reports whether the manifest declares capability c.
func (m Manifest) Has(c Capability) bool { return slices.Contains(m.Capabilities, c) }

// RequiredUnits are the ids of Requires.
func (m Manifest) RequiredUnits() []string {
	out := make([]string, len(m.Requires))
	for i, r := range m.Requires {
		out[i] = r.Unit
	}
	return out
}

// ConfigKeyOf finds the declaration of key, also by one of its aliases.
func (m Manifest) ConfigKeyOf(key string) (ConfigKey, bool) {
	for _, c := range m.Config {
		if c.Key == key || slices.Contains(c.Aliases, key) {
			return c, true
		}
	}
	return ConfigKey{}, false
}

// EgressAllows reports whether the manifest lets the unit dial host (a host name, no port): an
// exact entry, or "*.domain" for a name below domain (not domain itself).
func (m Manifest) EgressAllows(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, e := range m.Egress {
		if d, ok := strings.CutPrefix(e, "*."); ok {
			if strings.HasSuffix(host, "."+d) {
				return true
			}
		} else if host == e {
			return true
		}
	}
	return false
}
