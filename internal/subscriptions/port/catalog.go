package port

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// RulesKind is the subscriptions module's catalogue kind (ADR 0004 §3): how a pack's payee names
// make a subscription rent, insurance or telecom, the tax marks the module suggests, and the
// insurers whose contributions are already on the wage tax certificate. It lives in the port so
// that a pack's own tests link it (packs/<id> may import ports). The brands (who a subscription is
// with) are the merchant catalogue's subscriptions sections (finance/port.MerchantsKind).
var RulesKind = catalog.Kind[RulesFile, *RulesFile]{ID: "subscription_rules", Schema: 1, UniqueKeys: true,
	Check: checkRules}

func init() { catalog.Declare(RulesKind) }

// RulesFile is a file of subscription rules.
type RulesFile struct {
	catalog.Header `yaml:",inline"`
	// Categories are tried in order on a payee name; the first whose pattern matches wins.
	Categories []CategoryRule `json:"categories,omitempty" yaml:"categories,omitempty"`
	TaxHints   []TaxHintRule  `json:"tax_hints,omitempty" yaml:"tax_hints,omitempty"`
	Payroll    []PayrollRule  `json:"payroll,omitempty" yaml:"payroll,omitempty"`
}

// CatalogEntries lists the entries' common fields, of all three lists (their keys share one
// namespace).
func (f *RulesFile) CatalogEntries() []*catalog.Entry {
	return append(append(catalog.EntriesOf(f.Categories), catalog.EntriesOf(f.TaxHints)...),
		catalog.EntriesOf(f.Payroll)...)
}

// CategoryRule makes a payee name's subscription Category when Pattern (RE2) matches the name in
// lower case and folded (so the pattern is written in lower case).
type CategoryRule struct {
	catalog.Entry `yaml:",inline"`
	Category      string `json:"category" yaml:"category"`
	Pattern       string `json:"pattern" yaml:"pattern"`
}

// TaxHintRule suggests the tax mark Kind with the share Share for a subscription of Category,
// unless its name (lower case) contains one of Unless.
type TaxHintRule struct {
	catalog.Entry `yaml:",inline"`
	Category      string   `json:"category" yaml:"category"`
	Kind          string   `json:"kind" yaml:"kind"`
	Share         string   `json:"share" yaml:"share"`
	Unless        []string `json:"unless,omitempty" yaml:"unless,omitempty"`
}

// PayrollRule names insurers paid through payroll (Pattern, unless Not matches, both RE2 and
// case-insensitive): their contributions are on the wage tax certificate, so a tax mark would
// count them twice and none is suggested.
type PayrollRule struct {
	catalog.Entry `yaml:",inline"`
	Pattern       string `json:"pattern" yaml:"pattern"`
	Not           string `json:"not,omitempty" yaml:"not,omitempty"`
}

var reCategory = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

func checkRules(f *RulesFile) error {
	var errs []error
	fail := func(key, format string, args ...any) {
		errs = append(errs, fmt.Errorf("entry %q: %s", key, fmt.Sprintf(format, args...)))
	}
	compiles := func(key, what, p string) {
		if _, err := regexp.Compile(p); err != nil {
			fail(key, "%s: %v", what, err)
		}
	}
	dated := func(e *catalog.Entry) {
		if e.ValidFrom != "" || e.ValidTo != "" {
			fail(e.Key, "is not dated (no valid_from or valid_to)")
		}
	}
	for i := range f.Categories {
		c := &f.Categories[i]
		dated(&c.Entry)
		if !reCategory.MatchString(c.Category) {
			fail(c.Key, "category %q is not a category", c.Category)
		}
		if c.Pattern == "" {
			fail(c.Key, "pattern is empty")
		}
		compiles(c.Key, "pattern", c.Pattern)
	}
	for i := range f.TaxHints {
		h := &f.TaxHints[i]
		dated(&h.Entry)
		if !reCategory.MatchString(h.Category) {
			fail(h.Key, "category %q is not a category", h.Category)
		}
		if h.Kind != TaxVorsorge && h.Kind != TaxWerbungskosten {
			fail(h.Key, "kind %q is not %s or %s", h.Kind, TaxVorsorge, TaxWerbungskosten)
		}
		if s, err := decimal.NewFromString(h.Share); err != nil || !s.IsPositive() || s.GreaterThan(decimal.NewFromInt(1)) {
			fail(h.Key, "share %q is not in (0, 1]", h.Share)
		}
		for _, w := range h.Unless {
			if w == "" || w != strings.ToLower(w) {
				fail(h.Key, "unless: %q is not lower case", w)
			}
		}
	}
	for i := range f.Payroll {
		p := &f.Payroll[i]
		dated(&p.Entry)
		if p.Pattern == "" {
			fail(p.Key, "pattern is empty")
		}
		compiles(p.Key, "pattern", p.Pattern)
		if p.Not != "" {
			compiles(p.Key, "not", p.Not)
		}
	}
	return errors.Join(errs...)
}
