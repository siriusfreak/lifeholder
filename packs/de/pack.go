// Package de is the German country pack (ADR 0004 §1, §7): today the sixteen Länder with their
// holidays and the German deadline law (packs/de/region); the pack's data catalogues
// (packs/de/data: the finance and merchant catalogues, the mail, documents, tasks, retention,
// cases, emergency, fees and shipments data, the prompt fragments and the glossary); the German
// redaction recognisers (redact.go); and the German law of the core registers (packs/de/regimes:
// rent, consumer contracts, utilities, residence permits, the contents-insurance check). The German
// dunning law, tax system, payroll parser, capital-tax ledger and the pack-owned modules join it in
// later work packages (K9 continued, K10, T6, T8).
//
// It registers itself with the pack registry from its init; the composition root links it with a
// blank import, and the start enables it when LIFEHOLDER_PACKS names it or the installation's
// households are German (pack.Select). Its manifest's YAML form is lifeholder.unit.yaml; until
// the generator of F7 derives this Go manifest from it, pack_test.go keeps the two equal.
package de

import (
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/packs/de/data"
	demail "github.com/siriusfreak/lifeholder/packs/de/mail"
	deregimes "github.com/siriusfreak/lifeholder/packs/de/regimes"
	deregion "github.com/siriusfreak/lifeholder/packs/de/region"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// ID is the pack's id.
const ID = "de"

// Version is the pack's code version (its catalogues carry their own data versions).
const Version = "0.1.0"

// Pack is the German pack.
type Pack struct{}

var _ pack.Pack = Pack{}

func init() { pack.Register(Pack{}) }

// Manifest describes the pack.
func (Pack) Manifest() pack.Manifest {
	return pack.Manifest{
		ID:      ID,
		Country: deregion.Country,
		Version: Version,
		Regions: []pack.Region{
			{Code: "DE-BB", Name: "Brandenburg"},
			{Code: "DE-BE", Name: "Berlin"},
			{Code: "DE-BW", Name: "Baden-Württemberg"},
			{Code: "DE-BY", Name: "Bayern"},
			{Code: "DE-HB", Name: "Bremen"},
			{Code: "DE-HE", Name: "Hessen"},
			{Code: "DE-HH", Name: "Hamburg"},
			{Code: "DE-MV", Name: "Mecklenburg-Vorpommern"},
			{Code: "DE-NI", Name: "Niedersachsen"},
			{Code: "DE-NW", Name: "Nordrhein-Westfalen"},
			{Code: "DE-RP", Name: "Rheinland-Pfalz"},
			{Code: "DE-SH", Name: "Schleswig-Holstein"},
			{Code: "DE-SL", Name: "Saarland"},
			{Code: "DE-SN", Name: "Sachsen"},
			{Code: "DE-ST", Name: "Sachsen-Anhalt"},
			{Code: "DE-TH", Name: "Thüringen"},
		},
		// What every installation had before packs: Berlin (owner decision 7), its zone (the old
		// HOUSEHOLD_TZ default), EUR.
		Defaults: pack.Defaults{Region: deregion.DefaultRegion, TimeZone: "Europe/Berlin", Currency: "EUR",
			Locale: "de", AddressFormat: "de", FTSLanguage: "de"},
		Languages:  []string{"de"},
		LegalTerms: "de",
		// The tax pages' banner (web/src/modules/tax/i18n.ts): self-help for the own household's
		// return, §6 Nr. 2 StBerG, not tax advice. The text moves into the pack with K8.
		Disclaimer: "tax.banner.short",
	}
}

// Contribute hands the registry the pack's data folder, the Länder's calendars and rules, the
// German law of the core registers (packs/de/regimes) and the German mail signals (packs/de/mail).
func (Pack) Contribute(r *pack.Registrar) error {
	r.Catalogs(data.FS)
	deregimes.Contribute(r)
	pack.Provide[mailport.Signals](r, demail.Signals())
	for _, reg := range deregion.Regions() {
		r.Region(reg.Code, reg.Calendar, reg.Rules)
	}
	return nil
}
