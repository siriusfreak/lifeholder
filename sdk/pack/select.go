package pack

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Configuration names.
const (
	// EnvPacks lists the packs to enable (LIFEHOLDER_PACKS): ids separated by commas or spaces, or
	// "none" for an installation without packs. Unset: derived from the households (Select).
	EnvPacks = "LIFEHOLDER_PACKS"
	// EnvMultiCountry allows several enabled packs at once (LIFEHOLDER_MULTI_COUNTRY=1): an
	// experimental flag until households select their pack themselves (stage C1, ADR 0004 §4).
	EnvMultiCountry = "LIFEHOLDER_MULTI_COUNTRY"
)

// LegacyCountry is the country of a household whose country is still empty: every installation
// from before packs is German by construction (ADR 0004 §4, "the first upgrade"), so an existing
// household with an empty country counts as DE when the packs are chosen, before identity's fill
// writes the country at the same start.
const LegacyCountry = "DE"

// Config is the installation's pack configuration.
type Config struct {
	// Packs are the listed packs; nil when LIFEHOLDER_PACKS is unset (derive them), empty for
	// "none".
	Packs []string
	// MultiCountry allows several enabled packs.
	MultiCountry bool
}

// LoadConfig reads LIFEHOLDER_PACKS and LIFEHOLDER_MULTI_COUNTRY. A malformed value stops the
// start with its name; whether a listed pack is compiled in is Select's to say.
func LoadConfig(getenv func(string) string) (Config, error) {
	var c Config
	switch v := strings.TrimSpace(getenv(EnvMultiCountry)); strings.ToLower(v) {
	case "", "0", "false", "no":
	case "1", "true", "yes":
		c.MultiCountry = true
	default:
		return Config{}, fmt.Errorf("%s: %q is not 1 or 0", EnvMultiCountry, v)
	}
	raw := strings.TrimSpace(getenv(EnvPacks))
	if raw == "" {
		return c, nil
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	if len(fields) == 1 && strings.EqualFold(fields[0], "none") {
		c.Packs = []string{}
		return c, nil
	}
	c.Packs = []string{}
	for _, f := range fields {
		id := strings.ToLower(f)
		switch {
		case id == "none":
			return Config{}, fmt.Errorf("%s: none stands alone", EnvPacks)
		case !reID.MatchString(id):
			return Config{}, fmt.Errorf("%s: %q is not a pack id (de, nl, ...)", EnvPacks, f)
		case !slices.Contains(c.Packs, id):
			c.Packs = append(c.Packs, id)
		}
	}
	return c, nil
}

// Selection is which packs an installation enables, and why.
type Selection struct {
	// IDs are the packs to enable.
	IDs []string
	// From says where they come from: "LIFEHOLDER_PACKS", "households" (their countries) or
	// "new installation" (the country of the first household, no household yet).
	From string
	// Unserved are household countries without an enabled pack: their households run on the
	// country-neutral defaults.
	Unserved []string
}

// Select decides the packs to enable from the compiled ones; see Registry.Select.
func Select(cfg Config, households []string, newHousehold string) (Selection, error) {
	return compiled.Select(cfg, households, newHousehold)
}

// Select decides which of r's packs to enable (ADR 0004 §4, stage C2):
//
//   - LIFEHOLDER_PACKS lists them (each must be compiled in);
//   - otherwise the countries of the existing households, households lists them (one entry per
//     household or per distinct country; "" for a household whose country is still empty, which
//     counts as LegacyCountry);
//   - with no household yet, newHousehold: the country the first household will get
//     (HOUSEHOLD_COUNTRY, else the built-in default), "" for none.
//
// A country without a compiled pack enables nothing and is listed in Unserved. Several packs need
// MultiCountry: one country per installation until households choose their own pack.
func (r *Registry) Select(cfg Config, households []string, newHousehold string) (Selection, error) {
	compiled := r.Compiled()
	byCountry := map[string]string{}
	for _, m := range compiled {
		byCountry[m.Country] = m.ID
	}
	var sel Selection
	countries := uniqueCountries(households)
	switch {
	case cfg.Packs != nil:
		sel.From = EnvPacks
		var unknown []string
		for _, id := range cfg.Packs {
			if _, ok := r.Lookup(id); !ok {
				unknown = append(unknown, id)
				continue
			}
			sel.IDs = append(sel.IDs, id)
		}
		if len(unknown) > 0 {
			return Selection{}, fmt.Errorf("%s: %s not compiled into this binary (compiled: %s)", EnvPacks,
				strings.Join(unknown, ", "), strings.Join(r.ids(), ", "))
		}
	case len(countries) > 0:
		sel.From = "households"
		for _, c := range countries {
			if id, ok := byCountry[c]; ok {
				sel.IDs = append(sel.IDs, id)
			}
		}
	default:
		sel.From = "new installation"
		if c := strings.ToUpper(strings.TrimSpace(newHousehold)); c != "" {
			countries = []string{c}
			if id, ok := byCountry[c]; ok {
				sel.IDs = append(sel.IDs, id)
			}
		}
	}
	if sel.IDs == nil {
		sel.IDs = []string{}
	}
	enabled := map[string]bool{}
	for _, id := range sel.IDs {
		p, _ := r.Lookup(id)
		enabled[p.Manifest().Country] = true
	}
	for _, c := range countries {
		if !enabled[c] {
			sel.Unserved = append(sel.Unserved, c)
		}
	}
	if len(sel.IDs) > 1 && !cfg.MultiCountry {
		return Selection{}, errors.New(multiMessage(sel))
	}
	return sel, nil
}

func multiMessage(sel Selection) string {
	return fmt.Sprintf("several country packs (%s, from %s): one country per installation until households choose "+
		"their own pack; set %s to one of them, or %s=1 to run them together (experimental)",
		strings.Join(sel.IDs, ", "), sel.From, EnvPacks, EnvMultiCountry)
}

// uniqueCountries are the distinct countries of households, sorted, an empty one counted as
// LegacyCountry.
func uniqueCountries(households []string) []string {
	var out []string
	for _, c := range households {
		c = strings.ToUpper(strings.TrimSpace(c))
		if c == "" {
			c = LegacyCountry
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}
