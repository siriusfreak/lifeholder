// Package nl is the Dutch country pack (ADR 0004 §1, §8; roadmap §11, NL-0): the proof that the pack
// seams of R2 carry a second country. Today one region, NL, with the general holidays of the
// Algemene termijnenwet and its deadline law (packs/nl/region); the pack's data catalogues
// (packs/nl/data); the Dutch consumer-contract law (packs/nl/regimes); the BSN recogniser
// (redact.go); and the pack's own texts (texts_i18n.go: the disclaimer). No tax system yet (NL-1):
// every tax register answers tax.not_applicable for a Dutch household.
//
// It registers itself with the pack registry from its init; the composition root links it with a
// blank import, and the start enables it when LIFEHOLDER_PACKS names it or the installation's
// households are Dutch (pack.Select): one country per installation (owner decision 2), so a German
// installation that compiles it never enables it. Its manifest's YAML form is lifeholder.unit.yaml;
// pack_test.go keeps the two equal.
//
// Every Dutch value ships verified: false and the UI shows it "to verify" (owner decision 4) until a
// reviewer other than its author checks it (ADR 0004 §10).
package nl

import (
	"github.com/siriusfreak/lifeholder/packs/nl/data"
	nlregimes "github.com/siriusfreak/lifeholder/packs/nl/regimes"
	nlregion "github.com/siriusfreak/lifeholder/packs/nl/region"
	"github.com/siriusfreak/lifeholder/sdk/pack"
)

// ID is the pack's id.
const ID = "nl"

// Version is the pack's code version (its catalogues carry their own data versions).
const Version = "0.1.0"

// DisclaimerKey is the key of the pack's disclaimer in its own text catalogue (texts_i18n.go): a
// liability note, shown on every page that gives legal or tax hints for the Netherlands (ADR 0004
// §10).
const DisclaimerKey = "nl.disclaimer"

// Pack is the Dutch pack.
type Pack struct{}

var _ pack.Pack = Pack{}

func init() { pack.Register(Pack{}) }

// Manifest describes the pack.
func (Pack) Manifest() pack.Manifest {
	return pack.Manifest{
		ID:      ID,
		Country: nlregion.Country,
		Version: Version,
		Regions: []pack.Region{{Code: nlregion.Code, Name: "Nederland"}},
		Defaults: pack.Defaults{Region: nlregion.Code, TimeZone: "Europe/Amsterdam", Currency: "EUR",
			Locale: "nl", AddressFormat: "nl", FTSLanguage: "nl"},
		Languages:  []string{"nl"},
		LegalTerms: "nl",
		Disclaimer: DisclaimerKey,
	}
}

// Contribute hands the registry the pack's data folder, the region and the Dutch law of the core
// registers.
func (Pack) Contribute(r *pack.Registrar) error {
	r.Catalogs(data.FS)
	nlregimes.Contribute(r)
	reg := nlregion.Region()
	r.Region(reg.Code, reg.Calendar, reg.Rules)
	return nil
}
