// Package taxtest runs a tax system's case files (ADR 0006 §10).
//
// A case file is one tax year of one tax unit: the unit's members and their pack attributes, the
// year settings, items, facts and notices in the system's own vocabulary; what the evaluation must
// give (every variant with its Total, Withheld, Refund and the named lines that matter, and the
// findings by rule id); and where those figures come from (an official or published worked
// example, an official calculator run, or "own" for an edge case the pack's authors wrote down).
//
// Files live at <root>/<year>/<name>.yaml: packs/<id>/tax/testdata/cases for a pack, and
// internal/tax/testdata/cases for Germany until its content moves into packs/de (phase B). Run
// loads them strictly (an unknown field is an error), checks that every supported year has
// cases with at least one non-own source, and evaluates each case through the System as a
// subtest. The core runs the same harness for every pack; F7 aliases this package into sdk/.
//
// Stability: experimental
package taxtest

import (
	"bytes"
	"fmt"
	"regexp"
	"time"

	"github.com/shopspring/decimal"
	"go.yaml.in/yaml/v3"
)

// Case is one case file.
type Case struct {
	// Year is the tax year: the case's directory. Name is the file name without ".yaml", Path the
	// file below the root ("2025/single-employee.yaml"). Load sets all three.
	Year int    `yaml:"-"`
	Name string `yaml:"-"`
	Path string `yaml:"-"`

	// Description says what the case pins and why (required).
	Description string `yaml:"description"`
	Source      Source `yaml:"source"`
	// Today is the day the evaluation runs on (deadline and filing rules read it); nil = the
	// system's default for the year.
	Today *Date `yaml:"today"`
	// Viewer is the member whose scope the evaluation runs in (default: the first member).
	Viewer string `yaml:"viewer"`
	Unit   Unit   `yaml:"unit"`
	// Settings are the year settings in the system's vocabulary (what tax_years.settings and the
	// system's settings codec hold: the German assessment choice, an NL allocation).
	Settings Raw    `yaml:"settings"`
	Items    []Item `yaml:"items"`
	// Facts are the gathered facts by kind ("wages", "workdays", "capital_income", "de:capital_kap"),
	// each in the system's own shape.
	Facts   map[string]Raw `yaml:"facts"`
	Notices []Raw          `yaml:"notices"`
	Expect  Expect         `yaml:"expect"`
}

// SourceKind says where a case's expected figures come from.
type SourceKind string

const (
	// SourceOfficial: a worked example of a tax authority or ministry (BMF, Länder, Belastingdienst).
	SourceOfficial SourceKind = "official"
	// SourcePublished: a worked example published elsewhere (a handbook, a court decision).
	SourcePublished SourceKind = "published"
	// SourceCalculator: an official calculator run, recorded with its date and inputs.
	SourceCalculator SourceKind = "calculator"
	// SourceOwn: an edge case the pack's authors wrote down; the figures are the system's own.
	SourceOwn SourceKind = "own"
)

// Valid reports whether k is known.
func (k SourceKind) Valid() bool {
	switch k {
	case SourceOfficial, SourcePublished, SourceCalculator, SourceOwn:
		return true
	}
	return false
}

// Source is where the expected figures come from.
type Source struct {
	Kind  SourceKind `yaml:"kind"`
	Title string     `yaml:"title"`
	URL   string     `yaml:"url"`
	// Date is the example's publication date, the calculator run's date, or when an own case was
	// written.
	Date *Date `yaml:"date"`
	// Inputs are what was entered into the calculator (SourceCalculator).
	Inputs string `yaml:"inputs"`
}

// Unit is the tax unit of the case: its kind and members (ADR 0006 §4).
type Unit struct {
	Kind    string   `yaml:"kind"` // "de:couple", "nl:fiscal_partners"
	Members []Member `yaml:"members"`
}

// Member is a person of the unit. Items, facts and expected findings name persons by ID.
type Member struct {
	ID   string `yaml:"id"`
	Name string `yaml:"name"`
	Role string `yaml:"role"` // "de:taxpayer", "nl:partner"
	// From and To bound a part-year membership (nil = the whole year).
	From *Date `yaml:"from"`
	To   *Date `yaml:"to"`
	// Attrs are the pack's person attributes (the German tax class, church, state; an NL ruling).
	Attrs Raw `yaml:"attrs"`
}

// Item is a deductible position of the year.
type Item struct {
	Category    string `yaml:"category"`
	FormRef     string `yaml:"form_ref"`
	Person      string `yaml:"person"` // a member ID; "" = the unit's
	Description string `yaml:"description"`
	Amount      Amount `yaml:"amount"`
	// Qualifying is the part that counts, where the system distinguishes one (§35a labour, a
	// deductible share); nil = the whole amount, or the system's default.
	Qualifying *Amount `yaml:"qualifying"`
	Status     string  `yaml:"status"` // confirmed (the default) | suggested | rejected
	PaidOn     *Date   `yaml:"paid_on"`
	// Private keeps the item to its owner (the viewer).
	Private bool `yaml:"private"`
	// Evidence are the kinds of records backing the item ("document", "transaction").
	Evidence []string `yaml:"evidence"`
	Attrs    Raw      `yaml:"attrs"`
}

// Expect is what the evaluation must give.
type Expect struct {
	// Variants are every variant the system computes (the list is complete) with the figures that
	// matter; a nil figure is not compared.
	Variants []ExpectVariant `yaml:"variants"`
	// Chosen is the variant the year settings pick ("" = not compared).
	Chosen string `yaml:"chosen"`
	// Findings must each match a distinct finding of the evaluation.
	Findings []ExpectFinding `yaml:"findings"`
	// Absent are rule ids that must not fire.
	Absent []string `yaml:"absent"`
	// AllFindings: the listed findings are all of them.
	AllFindings bool `yaml:"all_findings"`
	// Tolerance is the largest difference an amount may have (an official example rounded to
	// euros); nil = exact.
	Tolerance *Amount `yaml:"tolerance"`
}

// ExpectVariant is one variant's expected figures.
type ExpectVariant struct {
	Key      string            `yaml:"key"` // "de:joint", "nl:optimal"
	Total    *Amount           `yaml:"total"`
	Withheld *Amount           `yaml:"withheld"`
	Refund   *Amount           `yaml:"refund"` // > 0 refund, < 0 back-payment
	Lines    map[string]Amount `yaml:"lines"`  // by line key ("de:est", "nl:box3.tax")
}

// ExpectFinding is a finding the evaluation must raise. Empty fields are not compared.
type ExpectFinding struct {
	Rule     string  `yaml:"rule"` // with or without the system's namespace ("R010", "de:R010")
	Key      string  `yaml:"key"`
	Variant  string  `yaml:"variant"`
	Severity string  `yaml:"severity"`
	Person   string  `yaml:"person"` // a member ID
	Effect   *Amount `yaml:"effect"`
	// Private: the finding is kept to the viewer (derived from data another member may not see).
	Private *bool `yaml:"private"`
}

// Amount is a decimal amount, read from the YAML text exactly (1299.00 is never a float).
type Amount struct{ decimal.Decimal }

// A builds an Amount from its text; it panics on a malformed one (for tests).
func A(s string) Amount { return Amount{decimal.RequireFromString(s)} }

// UnmarshalYAML reads a scalar as a decimal.
func (a *Amount) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: an amount is a number", n.Line)
	}
	d, err := decimal.NewFromString(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: amount %q: %w", n.Line, n.Value, err)
	}
	a.Decimal = d
	return nil
}

// Date is a calendar day (YYYY-MM-DD), at UTC midnight.
type Date struct{ time.Time }

// D builds a Date from its text; it panics on a malformed one (for tests).
func D(s string) Date {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return Date{t}
}

// UnmarshalYAML reads a YYYY-MM-DD scalar.
func (d *Date) UnmarshalYAML(n *yaml.Node) error {
	t, err := time.Parse(time.DateOnly, n.Value)
	if n.Kind != yaml.ScalarNode || err != nil {
		return fmt.Errorf("line %d: a date is YYYY-MM-DD, not %q", n.Line, n.Value)
	}
	d.Time = t
	return nil
}

// String is the YYYY-MM-DD form.
func (d Date) String() string { return d.Format(time.DateOnly) }

// Raw is a part of a case in a system's own shape, decoded by the system's adapter.
type Raw struct{ node *yaml.Node }

// UnmarshalYAML keeps the node.
func (r *Raw) UnmarshalYAML(n *yaml.Node) error {
	r.node = n
	return nil
}

// IsZero reports whether the case leaves the part out.
func (r Raw) IsZero() bool { return r.node == nil || r.node.Tag == "!!null" }

// Line is the part's line in the case file (0 = absent).
func (r Raw) Line() int {
	if r.node == nil {
		return 0
	}
	return r.node.Line
}

// Decode decodes the part into v strictly: a field v does not have is an error. An absent part
// leaves v as it is.
func (r Raw) Decode(v any) error {
	if r.IsZero() {
		return nil
	}
	b, err := yaml.Marshal(r.node)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("line %d: %w", r.node.Line, err)
	}
	return nil
}

// memberID is the shape of a member ID: the name items, facts and findings use.
var memberID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,39}$`)

// Member returns the member of an ID.
func (c *Case) Member(id string) (Member, bool) {
	for _, m := range c.Unit.Members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

// ViewerID is the member the evaluation runs as.
func (c *Case) ViewerID() string {
	if c.Viewer != "" || len(c.Unit.Members) == 0 {
		return c.Viewer
	}
	return c.Unit.Members[0].ID
}
