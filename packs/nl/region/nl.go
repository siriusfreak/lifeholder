// Package region is the Dutch implementation of the region port (ADR 0005 §4): one region, NL, over
// the pack's holiday catalogue (packs/nl/data/holidays/NL.yaml) and the deadline law of the
// Algemene termijnenwet and the Algemene wet bestuursrecht (rules.go).
//
// The package registers nothing itself: the Dutch pack (packs/nl) contributes the region through
// the pack registrar when it is enabled (Registrar.Region). No module imports it: they ask a
// region.Resolver (archtest packs_imports_test.go).
package region

import (
	"fmt"
	"io/fs"

	"github.com/siriusfreak/lifeholder/packs/nl/data"
	port "github.com/siriusfreak/lifeholder/sdk/region"
)

// Country is the Netherlands' ISO 3166-1 code.
const Country = "NL"

// Code is the one Dutch region: the country as a whole (ADR 0004 §1, "NL has one region").
const Code = "NL"

var nl = mustLoad(data.FS)

// mustLoad reads the holiday catalogue; a broken file stops the binary naming the file and the entry
// (ADR 0004 §3).
func mustLoad(fsys fs.FS) port.Region {
	r, err := load(fsys)
	if err != nil {
		panic("packs/nl/region: " + err.Error())
	}
	return r
}

func load(fsys fs.FS) (port.Region, error) {
	const name = "holidays/" + Code + ".yaml"
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		return port.Region{}, err
	}
	c, err := port.ParseHolidayCatalog(name, b)
	if err != nil {
		return port.Region{}, err
	}
	if c.Region != Code || c.Country != Country {
		return port.Region{}, fmt.Errorf("%s: region %s of country %s, want %s of %s", name, c.Region, c.Country, Code, Country)
	}
	cal, err := port.NewCatalogCalendar(c)
	if err != nil {
		return port.Region{}, fmt.Errorf("%s: %w", name, err)
	}
	return port.Region{Code: Code, Country: Country, Name: c.Name, Calendar: cal, Rules: NewRules(cal)}, nil
}

// Region is the Netherlands.
func Region() port.Region { return nl }

// Registration is the Netherlands as the region port registers it: one region, the default.
func Registration() port.Country {
	return port.Country{Code: Country, Default: Code, Regions: []port.Region{nl}}
}
