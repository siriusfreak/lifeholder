package tax

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	purport "github.com/siriusfreak/lifeholder/internal/taxpurchases/port"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The German tax catalogue (ADR 0006 §6): the lists the web app kept as constants
// (web/src/modules/tax/constants.ts), the form order of the filing sheet, the summary lines of the
// estimate and the sections of the tax pages, as the German system declares them. The values are
// the vocabularies the system validates (vocab.go), so the catalogue offers nothing a write would
// refuse; the labels are catalogueTexts.

var _ taxsys.Cataloguer = deSystem{}

// Texts implements taxsys.Cataloguer.
func (deSystem) Texts() taxsys.TextCatalogue { return deTexts{} }

// catalogueCategories are the item categories in the order a person picks them: the core's, then
// Unterhalt and the medical track's (which their init functions append to Categories, after this
// list is built).
var catalogueCategories = append(slices.Clone(Categories), CatUnterhalt, CatKrankheit, CatPflege)

// catalogueLineCategories are the purchase line categories a person picks, in the classifier's
// order, then the states only the register sets.
var catalogueLineCategories = []purport.LineCategory{purport.LineArbeitsmittel, purport.LineFortbildung,
	purport.LineGewerkschaft, purport.LineWKOther, purport.LineSpende, purport.LineHandwerker, purport.LineHaushaltsnah,
	purport.LineKrankheit, purport.LineNone, purport.LineUnclassified, purport.LineInsurance}

// lineSubcategories are the subcategories a person may pick per line category (the classifier's
// enum, llmSubcategories, narrowed to the ones that fit the category).
var lineSubcategories = map[purport.LineCategory][]string{
	purport.LineArbeitsmittel: {"computer", "peripheral", "software_cloud", "software_licence", "phone", "furniture",
		"literature", "clothing", "tools", "other"},
	purport.LineFortbildung:  {"course", "exam", "literature", "other"},
	purport.LineGewerkschaft: {"union"},
	purport.LineWKOther:      {"steuerberatung", "telekommunikation_20", "application", "moving", "other"},
	purport.LineHandwerker:   {"service_labour", "other"},
	purport.LineHaushaltsnah: {"cleaning", "gardening", "other"},
}

// catalogueForms are the Anlagen in the filing sheet's order.
var catalogueForms = []Form{FormMain, FormN, FormKAP, FormKAPINV, FormVorsorge, FormSonder, FormHaushaltsnah, FormAV,
	FormUnterhalt, FormAGB}

// catalogueSections are the sections of the tax pages (web/src/modules/tax/paths.ts), page by page.
var catalogueSections = []struct{ page, section string }{
	{"expenses", "purchases"}, {"expenses", "workroom"}, {"expenses", "trips"}, {"expenses", "insurances"},
	{"expenses", "medical"}, {"expenses", "unterhalt"}, {"expenses", "nebenkosten"},
	{"declaration", "items"}, {"declaration", "sheet"}, {"declaration", "checks"},
	{"year", "params"}, {"year", "bescheid"}, {"year", "simulator"},
}

// summaryLines are the lines of a German variant (sysVariant) in the estimate's order.
var summaryLines = []struct {
	key   string
	flags []string
}{
	{"de:zve", nil},
	{"de:est", nil},
	{"de:credit_35a", []string{taxsys.FlagCredit, taxsys.FlagHideZero}},
	{"de:soli", []string{taxsys.FlagHideZero}},
	{"de:kist", []string{taxsys.FlagHideZero}},
	{"de:capital_tax", []string{taxsys.FlagHideZero}},
	{"de:capital_withheld", []string{taxsys.FlagPersonOnly, taxsys.FlagHideZero}},
}

// German person attributes are columns of their own (tax class, church, Land): attrs stays the
// empty object (Validate). The year settings are the two columns the settings codec reads.
var (
	dePersonAttrsSchema  = json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
	deYearSettingsSchema = json.RawMessage(`{"type":"object","properties":{` +
		`"assessment":{"type":"string","enum":["auto","joint","separate"],"default":"auto"},` +
		`"with_advisor":{"type":"boolean","default":false}}}`)
)

// Catalogue implements taxsys.Cataloguer: every supported year has the same lists.
func (s deSystem) Catalogue(year int, loc i18n.Locale) (taxsys.Catalogue, bool) {
	yp, ok := taxsys.YearOf(s, year)
	if !ok {
		return taxsys.Catalogue{}, false
	}
	texts := s.Texts()
	entry := func(labelKey, key, parent string, flags ...string) taxsys.Entry {
		label, lang, _ := texts.Label(labelKey, loc)
		hint, _, _ := texts.Label(labelKey+taxsys.HintSuffix, loc)
		return taxsys.Entry{Key: key, LabelKey: labelKey, Label: label, Lang: lang, Parent: parent, Flags: flags, Hint: hint}
	}
	c := taxsys.Catalogue{Jurisdiction: deJurisdiction, Year: year, ParamsVersion: yp.Version,
		PersonAttrs: dePersonAttrsSchema, YearSettings: deYearSettingsSchema}
	for _, r := range taxsys.Registers {
		c.Registers = append(c.Registers, entry("register."+r, r, ""))
	}
	for _, cat := range catalogueCategories {
		var flags []string
		if cat.PerPerson() {
			flags = append(flags, taxsys.FlagPerPerson)
		}
		if cat.Is35a() {
			flags = append(flags, taxsys.FlagQualifyingPart)
		}
		if !cat.Valid() { // only rules write it (CreateItem refuses it): none in DE
			flags = append(flags, taxsys.FlagRuleOnly)
		}
		c.Categories = append(c.Categories, entry("category."+string(cat), string(cat), string(cat.Form()), flags...))
	}
	for _, f := range catalogueForms {
		c.Forms = append(c.Forms, entry("form."+string(f), string(f), ""))
	}
	c.Choices = deChoices(entry, texts, loc)
	for _, lc := range catalogueLineCategories {
		var flags []string
		switch lc {
		case purport.LineNone:
		case purport.LineUnclassified, purport.LineInsurance:
			flags = []string{taxsys.FlagRuleOnly}
		default:
			flags = []string{taxsys.FlagDeductible}
		}
		e := entry("line_category."+string(lc), string(lc), "", flags...)
		for _, sub := range lineSubcategories[lc] {
			e.Children = append(e.Children, entry("subcategory."+sub, sub, string(lc)))
		}
		c.LineCategories = append(c.LineCategories, e)
	}
	for _, d := range Depreciations {
		c.Depreciations = append(c.Depreciations, entry("depreciation."+d, d, ""))
	}
	for _, it := range append(slices.Clone(InsuranceTypes[1:]), InsuranceTypes[0]) { // "unknown" last, as the picker shows it
		c.InsuranceTypes = append(c.InsuranceTypes, entry("insurance."+it, it, ""))
	}
	listed := map[string]bool{}
	for _, d := range s.Deadlines(year, nil, nil) {
		listed[d.Kind] = listed[d.Kind] || d.Listed
	}
	for _, k := range deDeadlineKinds {
		var flags []string
		if listed[string(k)] {
			flags = []string{taxsys.FlagListed}
		}
		c.DeadlineKinds = append(c.DeadlineKinds, entry("deadline."+string(k), string(k), "", flags...))
	}
	for _, l := range summaryLines {
		c.SummaryLines = append(c.SummaryLines, entry("line."+l.key[len("de:"):], l.key, "", l.flags...))
	}
	for _, sec := range catalogueSections {
		c.Sections = append(c.Sections, entry("section."+sec.page+"."+sec.section, sec.section, sec.page))
	}
	if p, ok := ParamsFor(year); ok {
		for _, np := range yearParams(p) {
			c.Params = append(c.Params, entry("param."+np.Key, np.Key, ""))
		}
	}
	return c, true
}

// deDeadlineKinds are the German deadline kinds: the listed ones, then the announced ones, as
// Deadlines returns them.
var deDeadlineKinds = []DeadlineKind{DeadlineFiling, DeadlineAdvisor, DeadlineVoluntary, DeadlineLossCertif,
	DeadlineLStErm, DeadlinePrepayQ1, DeadlinePrepayQ2, DeadlinePrepayQ3, DeadlinePrepayQ4, DeadlineBasisrente}

// deChoices are the year's assessment and a person's tax class, church, Land and commute claim.
func deChoices(entry func(labelKey, key, parent string, flags ...string) taxsys.Entry, texts taxsys.TextCatalogue,
	loc i18n.Locale) []taxsys.Choice {
	choice := func(key, scope, def string, options []string) taxsys.Choice {
		label, lang, _ := texts.Label("choice."+key, loc)
		ch := taxsys.Choice{Key: key, Scope: scope, LabelKey: "choice." + key, Label: label, Lang: lang, Default: def}
		for _, o := range options {
			ch.Options = append(ch.Options, entry("choice."+key+"."+o, o, ""))
		}
		return ch
	}
	strs := func(cs []Church) []string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = string(c)
		}
		return out
	}
	return []taxsys.Choice{
		choice(deSettingAssessment, taxsys.ScopeYear, string(ChoiceAuto),
			[]string{string(ChoiceAuto), string(ChoiceJoint), string(ChoiceSeparate)}),
		choice("tax_class", taxsys.ScopePerson, "", TaxClasses),
		choice("church", taxsys.ScopePerson, string(ChurchNone), strs(Churches)),
		choice("state", taxsys.ScopePerson, "", States),
		choice("commute_mode", taxsys.ScopePerson, string(CommuteAuto), []string{string(CommuteAuto), string(CommutePauschale)}),
	}
}

// Catalogue is the catalogue of year's tax system with its labels in the caller's language
// (GetTaxCatalogue).
func (s *Service) Catalogue(ctx context.Context, sc scope.Scope, year int) (taxsys.Catalogue, error) {
	sys, err := s.system(year)
	if err != nil {
		return taxsys.Catalogue{}, err
	}
	loc := i18n.Reference
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		members, err := listMembers(ctx, tx)
		if err != nil {
			return err
		}
		if i := slices.IndexFunc(members, func(m member) bool { return m.ID == sc.UserID }); i >= 0 {
			loc = callerLanguage(members[i].Locale)
		}
		return nil
	}); err != nil {
		return taxsys.Catalogue{}, err
	}
	c, ok := taxsys.CatalogueOf(sys, year, loc)
	if !ok {
		return taxsys.Catalogue{}, fmt.Errorf("%w: %d: the tax system has no catalogue", ErrUnsupported, year)
	}
	return c, nil
}

// callerLanguage is a member's stored language (users.locale) for labels, which may be any locale
// the build offers (callerLocale knows only the finding texts' two); en when it is not a locale.
func callerLanguage(stored string) i18n.Locale {
	loc, err := i18n.Parse(stored)
	if err != nil {
		return i18n.Reference
	}
	return loc
}
