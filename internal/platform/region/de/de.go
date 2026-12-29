// Package de is the old home of the German region (K1), kept as an alias of packs/de/region for
// the region tests of ten modules that still import it (frist is deleted, calendar's production
// code and the composition root no longer import it: the root links packs/de).
// Its init registers the German regions with the region port, as it always did, so region.Default
// stays DE-BE for them; the German pack registers the same regions again when it is enabled, which
// changes nothing (region.Register accepts an identical registration), and its region.Enable then
// decides which countries answer.
//
// Deprecated: use a region.Resolver (modules) or packs/de/region (the German pack and its tests).
// This package is the one core package that may import packs/** (archtest packs_imports_test.go),
// and only until its importers are gone.
package de

import (
	"time"

	deregion "github.com/siriusfreak/lifeholder/packs/de/region"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Country is Germany's ISO 3166-1 code.
const Country = deregion.Country

// DefaultRegion is the region of a German household without one of its own.
const DefaultRegion = deregion.DefaultRegion

// Appeal kinds of the German regions.
const (
	Einspruch   = deregion.Einspruch
	Widerspruch = deregion.Widerspruch
)

// FourDayRuleFrom is the first posting day the four-day Bekanntgabe rule applies to.
var FourDayRuleFrom time.Time = deregion.FourDayRuleFrom

func init() { region.Register(deregion.Registration()) }

// NewRules returns the German deadline law over cal, the calendar of one Land.
func NewRules(cal region.Calendar) region.DeadlineRules { return deregion.NewRules(cal) }

// Regions lists the German regions, by code.
func Regions() []region.Region { return deregion.Regions() }

// Region returns the German region of code.
func Region(code string) (region.Region, bool) { return deregion.Region(code) }

// Berlin returns DE-BE.
func Berlin() region.Region { return deregion.Berlin() }
