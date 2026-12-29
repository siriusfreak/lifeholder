// Package region is the region port of ADR 0005: legal calendars (holidays by purpose) and the
// deadline law of a region, behind interfaces every module can use without knowing the country.
//
// Days are calendar days as UTC midnight (time.Time), the form frist and the DATE columns use; Day
// turns an instant into one. A Calendar answers which days are working days for a Purpose (ForWork:
// paydays, office days, budget edges; ForDeadline: statutory and procedural deadlines); the two
// differ where a country has days that extend a deadline but are not days off (NL). DeadlineRules
// hold the arithmetic: month addition, rolling a term's end, when a decision counts as served and
// when an appeal is due.
//
// What lives here:
//
//   - the interfaces and value types (region.go);
//   - the one Easter computation of the platform (easter.go);
//   - the holiday catalogue engine (holidays.go): holidays are data, fixed dates, Easter offsets,
//     weekday rules and one-off days with validity, the work/deadline flags and a source each;
//   - the neutral region (neutral.go): weekends only, no holidays, Served is the issue date, no
//     appeal kinds; the default of a household whose country has no implementation;
//   - the registry of country implementations and the installation default (registry.go);
//   - resolvers that pick the caller's household's region (resolver.go).
//
// Country implementations reach the registry through the pack registry (sdk/pack,
// ADR 0004 §1): an enabled pack contributes its regions (pack.Registrar.Region), the registry
// registers them here and enables exactly the enabled packs' countries (Enable), so Default is the
// default region of the only enabled pack and a household of a country without an enabled pack
// gets the neutral region. Before any Enable (tests, tools) every registered country counts. The
// German implementation is packs/de/region (K4); internal/platform/region/de is its deprecated
// alias, whose init still registers the Länder for the importers it had.
//
// Stability: experimental
package region
