package taxsys

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// Catalogue is what a tax system declares for one year (ADR 0006 §6): the registers it serves, the
// values of its opened vocabularies with their labels, the lines of its variants, the sections of
// its pages and the JSON Schemas of its person attributes and year settings. Clients read it
// instead of fixed lists of their own (the web app, agent tools); the engine reads the registers
// from it. Every list is in display order.
type Catalogue struct {
	Jurisdiction  string
	Year          int
	ParamsVersion string
	// Registers are the engine's registers the system uses (RegisterPurchases, ...). A register
	// it does not list answers ErrNotApplicable for its years.
	Registers []Entry
	// Categories are the item categories (FieldItemCategory); Parent is the category's form.
	Categories []Entry
	// Forms are the forms of the return (FieldFindingForm), in the worksheet's order.
	Forms []Entry
	// Choices are the year settings and the person attributes a person picks from a list.
	Choices []Choice
	// LineCategories are a purchase line's categories (FieldPurchaseCategory); Children are the
	// subcategories a person may pick for it.
	LineCategories []Entry
	// Depreciations are the depreciation methods of a purchase line (FieldDepreciation).
	Depreciations []Entry
	// InsuranceTypes are the policy types of the insurance register (FieldInsuranceType).
	InsuranceTypes []Entry
	// DeadlineKinds are the kinds of Deadline.Kind; FlagListed marks the ones the year lists.
	DeadlineKinds []Entry
	// SummaryLines declare every Line.Key a variant or a person's outcome carries, in the order
	// a summary shows them.
	SummaryLines []Entry
	// Sections are the sections of the tax pages the system fills; Parent is the page (view).
	Sections []Entry
	// PersonAttrs is the JSON Schema of a person's attributes (tax_persons.attrs).
	PersonAttrs json.RawMessage
	// YearSettings is the JSON Schema of the year's settings as the settings codec reads them.
	YearSettings json.RawMessage
	// Params label the year's parameters (YearParams.List, NamedParam.Key), in their order.
	Params []Entry
}

// Entry is one value of a catalogue list.
type Entry struct {
	Key string // the value the API and the database carry ("wk.arbeitsmittel", "N", "de:est")
	// LabelKey is the key of the label in the system's texts (Texts).
	LabelKey string
	// Label is the label in the caller's locale; Lang is its language when that is not the
	// caller's: a legal term stays in the system's language ("de"), in every locale.
	Label string
	Lang  string
	// Parent is the entry of another list this one belongs to: a category's form, a section's
	// page ("" = none).
	Parent string
	Flags  []string
	// Children are the entry's own values (a line category's subcategories).
	Children []Entry
	// Hint says what picking the entry means, in the caller's locale ("" = none): the text of
	// LabelKey + HintSuffix in the system's texts, when it has one.
	Hint string
}

// HintSuffix is the suffix of a label key whose text is the entry's hint ("choice.commute_mode.auto"
// → "choice.commute_mode.auto.hint").
const HintSuffix = ".hint"

// Has reports whether e carries flag.
func (e Entry) Has(flag string) bool { return slices.Contains(e.Flags, flag) }

// Choice is a setting picked from a list: a year setting (ScopeYear, a key of the settings
// object) or a person attribute (ScopePerson).
type Choice struct {
	Key      string
	Scope    string
	LabelKey string
	Label    string
	Lang     string
	Options  []Entry
	// Default is the option a year or person without a stored value reads ("" = none).
	Default string
}

// Registers of the engine (ADR 0006 §1): a system serves those its catalogue lists.
const (
	RegisterPurchases  = "purchases"
	RegisterInsurances = "insurances"
	RegisterTrips      = "trips"
	RegisterDonations  = "donations"
	RegisterNotices    = "notices"
)

// Registers lists every register, in the engine's order.
var Registers = []string{RegisterPurchases, RegisterInsurances, RegisterTrips, RegisterDonations, RegisterNotices}

// Choice scopes.
const (
	ScopeYear   = "year"
	ScopePerson = "person"
)

// Entry flags.
const (
	// FlagPerPerson: an item of the category belongs to one person, never to the household.
	FlagPerPerson = "per_person"
	// FlagQualifyingPart: only a part of the amount counts, which a person enters (DE §35a: the
	// labour share).
	FlagQualifyingPart = "qualifying_part"
	// FlagRuleOnly: only the system's rules write the value; a person does not pick it.
	FlagRuleOnly = "rule_only"
	// FlagCredit: a summary line that is subtracted from the tax (shown negative).
	FlagCredit = "credit"
	// FlagHideZero: a summary line a summary leaves out while it is zero.
	FlagHideZero = "hide_zero"
	// FlagPersonOnly: a summary line only a person's outcome carries.
	FlagPersonOnly = "person_only"
	// FlagListed: a deadline kind the year lists (Deadline.Listed); the others are only announced.
	FlagListed = "listed"
	// FlagDeductible: a purchase line category that goes into the return.
	FlagDeductible = "deductible"
)

// Flags lists every flag.
var Flags = []string{FlagPerPerson, FlagQualifyingPart, FlagRuleOnly, FlagCredit, FlagHideZero, FlagPersonOnly,
	FlagListed, FlagDeductible}

// Cataloguer is the part of System that declares a catalogue (ADR 0006 §1, §6). The engine asks a
// system for it by type assertion (CatalogueOf), so a system without one keeps working: it has no
// catalogue and serves no register.
type Cataloguer interface {
	// Catalogue is the year's catalogue with its labels in loc (ok = false: a year the system
	// does not support).
	Catalogue(year int, loc i18n.Locale) (Catalogue, bool)
	// Texts are the system's labels by key, the source of every LabelKey of its catalogues.
	Texts() TextCatalogue
}

// TextCatalogue is a system's labels by a key local to it ("category.wk.arbeitsmittel").
type TextCatalogue interface {
	// Keys lists every label key.
	Keys() []string
	// Label is key's label in loc and the label's language when it is not loc's ("" = loc's).
	Label(key string, loc i18n.Locale) (label, lang string, ok bool)
}

// CatalogueOf is s's catalogue of year in loc (ok = false: s declares none, or not for that year).
func CatalogueOf(s System, year int, loc i18n.Locale) (Catalogue, bool) {
	c, ok := s.(Cataloguer)
	if !ok {
		return Catalogue{}, false
	}
	return c.Catalogue(year, loc)
}

// ErrNotApplicable is what a register answers for a year whose system does not list it (ADR 0004
// §6): the API's tax.not_applicable.
var ErrNotApplicable = errors.New("taxsys: the register does not apply to this tax system")

// Serves reports whether the catalogue lists register.
func (c Catalogue) Serves(register string) bool {
	_, ok := FindEntry(c.Registers, register)
	return ok
}

// CheckRegister is nil when the catalogue serves register, else ErrNotApplicable naming it.
func (c Catalogue) CheckRegister(register string) error {
	if c.Serves(register) {
		return nil
	}
	return fmt.Errorf("%w: %s in %s %d", ErrNotApplicable, register, c.Jurisdiction, c.Year)
}

// FindEntry is the entry of es with key.
func FindEntry(es []Entry, key string) (Entry, bool) {
	i := slices.IndexFunc(es, func(e Entry) bool { return e.Key == key })
	if i < 0 {
		return Entry{}, false
	}
	return es[i], true
}

// FindChoice is the choice of c with key.
func (c Catalogue) FindChoice(key string) (Choice, bool) {
	i := slices.IndexFunc(c.Choices, func(ch Choice) bool { return ch.Key == key })
	if i < 0 {
		return Choice{}, false
	}
	return c.Choices[i], true
}

var (
	lineKey    = regexp.MustCompile(`^[a-z]{2,8}:[a-z0-9_.]{1,60}$`)
	sectionKey = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

// Check reports what makes c unusable as s's catalogue: a list value s does not validate for its
// field, a key twice in a list, an entry without a label or a label key Texts does not have, a
// category whose form is not listed, an unknown register, flag or choice scope, a summary line
// outside s's namespace, a schema that is not a JSON object. The catalogue tests of every system
// run it for each supported year (ADR 0006 §10).
func (c Catalogue) Check(s System) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if c.Jurisdiction != s.Jurisdiction() {
		fail("jurisdiction %q, the system's is %q", c.Jurisdiction, s.Jurisdiction())
	}
	if _, ok := YearOf(s, c.Year); !ok {
		fail("year %d is not supported", c.Year)
	}
	var texts TextCatalogue
	if ct, ok := s.(Cataloguer); ok {
		texts = ct.Texts()
	}
	var entries func(list string, es []Entry, valid func(Entry) error)
	entries = func(list string, es []Entry, valid func(Entry) error) {
		seen := map[string]bool{}
		for _, e := range es {
			if seen[e.Key] {
				fail("%s: %q twice", list, e.Key)
			}
			seen[e.Key] = true
			if e.Label == "" || e.LabelKey == "" {
				fail("%s: %q has no label", list, e.Key)
			} else if texts != nil {
				if _, _, ok := texts.Label(e.LabelKey, i18n.Reference); !ok {
					fail("%s: %q: label key %q is not in the system's texts", list, e.Key, e.LabelKey)
				}
			}
			for _, f := range e.Flags {
				if !slices.Contains(Flags, f) {
					fail("%s: %q: unknown flag %q", list, e.Key, f)
				}
			}
			if valid != nil {
				if err := valid(e); err != nil {
					fail("%s: %w", list, err)
				}
			}
		}
	}
	field := func(f Field) func(Entry) error {
		return func(e Entry) error { return ValidateValue(s, f, e.Key) }
	}
	entries("registers", c.Registers, func(e Entry) error {
		if !slices.Contains(Registers, e.Key) {
			return fmt.Errorf("unknown register %q", e.Key)
		}
		return nil
	})
	entries("forms", c.Forms, field(FieldFindingForm))
	entries("categories", c.Categories, func(e Entry) error {
		if err := ValidateValue(s, FieldItemCategory, e.Key); err != nil {
			return err
		}
		if _, ok := FindEntry(c.Forms, e.Parent); !ok {
			return fmt.Errorf("%q: form %q is not listed", e.Key, e.Parent)
		}
		return nil
	})
	entries("line categories", c.LineCategories, func(e Entry) error {
		if err := ValidateValue(s, FieldPurchaseCategory, e.Key); err != nil {
			return err
		}
		entries("subcategories of "+e.Key, e.Children, nil)
		return nil
	})
	entries("depreciations", c.Depreciations, field(FieldDepreciation))
	entries("insurance types", c.InsuranceTypes, field(FieldInsuranceType))
	entries("deadline kinds", c.DeadlineKinds, nil)
	entries("params", c.Params, nil)
	ns := Namespace(s.Jurisdiction()) + ":"
	entries("summary lines", c.SummaryLines, func(e Entry) error {
		if !lineKey.MatchString(e.Key) || !strings.HasPrefix(e.Key, ns) {
			return fmt.Errorf("%q is not a line key of namespace %s", e.Key, ns)
		}
		return nil
	})
	entries("sections", c.Sections, func(e Entry) error {
		if !sectionKey.MatchString(e.Key) || !sectionKey.MatchString(e.Parent) {
			return fmt.Errorf("%q of page %q: a section and its page are lower snake case", e.Key, e.Parent)
		}
		return nil
	})
	seen := map[string]bool{}
	for _, ch := range c.Choices {
		if seen[ch.Key] {
			fail("choices: %q twice", ch.Key)
		}
		seen[ch.Key] = true
		if ch.Scope != ScopeYear && ch.Scope != ScopePerson {
			fail("choices: %q: scope %q", ch.Key, ch.Scope)
		}
		if ch.Label == "" || ch.LabelKey == "" {
			fail("choices: %q has no label", ch.Key)
		}
		entries("choice "+ch.Key, ch.Options, nil)
		if _, ok := FindEntry(ch.Options, ch.Default); ch.Default != "" && !ok {
			fail("choices: %q: default %q is not an option", ch.Key, ch.Default)
		}
	}
	for name, schema := range map[string]json.RawMessage{"person attributes": c.PersonAttrs, "year settings": c.YearSettings} {
		if !jsonObject(schema) {
			fail("%s: the schema is not a JSON object", name)
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("taxsys: catalogue %s %d: %w", c.Jurisdiction, c.Year, err)
	}
	return nil
}

// CheckLines reports the line keys of r that the catalogue does not declare (ADR 0006 §10: every
// line key is declared in the catalogue), the variants' and their persons' alike.
func (c Catalogue) CheckLines(r Result) error {
	var errs []error
	check := func(where string, ls []Line) {
		for _, l := range ls {
			if _, ok := FindEntry(c.SummaryLines, l.Key); !ok {
				errs = append(errs, fmt.Errorf("%s: line %q is not declared", where, l.Key))
			}
		}
	}
	for _, v := range r.Variants() {
		check(v.Key, v.Lines)
		for _, p := range v.PerPerson {
			check(v.Key+" "+p.Person.String(), p.Lines)
		}
	}
	return errors.Join(errs...)
}
