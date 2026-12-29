// Package region is the German implementation of the region port (ADR 0005): the sixteen Länder
// as regions over the pack's holiday catalogues (packs/de/data/holidays/<code>.yaml) and the German
// deadline law (rules.go, the bodies of the old tasks/port/frist).
//
// DE-BE is the calendar every installation had before regions: its catalogue equals frist and
// calendar.BerlinHolidays day for day from 1990 to 2100 (parity_test.go), with one addition, the
// one-off holiday of 17 June 2028, which falls on a Saturday. Its entries are verified; the other
// fifteen Länder ship verified: false until a second reviewer checks them against the Länder
// holiday laws (ADR 0004 §10).
//
// What the catalogues do not model: holidays before 1995 that no longer exist (Buß- und Bettag
// outside Sachsen until 1994), the one-off Reformationstag of 2017 in every Land, and holidays of
// single municipalities, which are listed with work and deadline false (a deadline is never
// extended by a holiday that may not apply at the place in question).
//
// The package registers nothing itself: the German pack (packs/de) contributes the regions through
// the pack registrar when it is enabled (Registrar.Region), which registers them with the region
// port. It moved here from internal/platform/region/de with the pack registry (K4); that package
// is a deprecated alias for the importers it had, and no module imports either: they ask a
// region.Resolver (archtest frist_imports_test.go, packs_imports_test.go).
package region

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/packs/de/data"
	port "github.com/siriusfreak/lifeholder/sdk/region"
)

// Country is Germany's ISO 3166-1 code.
const Country = "DE"

// DefaultRegion is the region of a German household without one of its own: Berlin, the calendar
// of every installation from before regions (owner decision of 2026-12-25, roadmap §13).
const DefaultRegion = "DE-BE"

var regions = mustLoad(data.FS)

// mustLoad reads every holiday catalogue of fsys; a broken file stops the binary naming the file
// and the entry (ADR 0004 §3).
func mustLoad(fsys fs.FS) []port.Region {
	out, err := load(fsys)
	if err != nil {
		panic("packs/de/region: " + err.Error())
	}
	return out
}

// load reads holidays/*.yaml of fsys (the pack's data folder), one file per Land named after its
// code.
func load(fsys fs.FS) ([]port.Region, error) {
	names, err := fs.Glob(fsys, "holidays/*.yaml")
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("no holiday catalogues")
	}
	slices.Sort(names)
	var out []port.Region
	for _, name := range names {
		b, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		c, err := port.ParseHolidayCatalog(name, b)
		if err != nil {
			return nil, err
		}
		if want := strings.TrimSuffix(path.Base(name), ".yaml"); c.Region != want {
			return nil, fmt.Errorf("%s: region %s does not match the file name", name, c.Region)
		}
		if c.Country != Country {
			return nil, fmt.Errorf("%s: country %s is not %s", name, c.Country, Country)
		}
		cal, err := port.NewCatalogCalendar(c)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, port.Region{Code: c.Region, Country: Country, Name: c.Name, Calendar: cal, Rules: NewRules(cal)})
	}
	return out, nil
}

// Registration is Germany as the region port registers it: the Länder, DE-BE the default.
func Registration() port.Country {
	return port.Country{Code: Country, Default: DefaultRegion, Regions: Regions()}
}

// Regions lists the German regions, by code.
func Regions() []port.Region { return slices.Clone(regions) }

// Region returns the German region of code.
func Region(code string) (port.Region, bool) {
	i := slices.IndexFunc(regions, func(r port.Region) bool { return r.Code == code })
	if i < 0 {
		return port.Region{}, false
	}
	return regions[i], true
}

// Berlin returns DE-BE, the region frist and calendar.BerlinHolidays delegate to.
func Berlin() port.Region {
	r, ok := Region(DefaultRegion)
	if !ok {
		panic("packs/de/region: no catalogue for " + DefaultRegion)
	}
	return r
}
