# ADR 0005: The region port: legal calendars and deadline rules

- Status: Proposed
- Date: 2026-12-24
- Related: ADR 0004 (packs), 0006 (tax deadlines)

## Context

Deadline arithmetic lives in `internal/tasks/port/frist/frist.go`: `Day` (`:19`), `IsHoliday` (`:51`), `IsWorkday`
(`:69`), `NextWorkday` (`:76`), `AddMonths` (`:86`, §188 BGB), `Bekanntgabe` (`:95`, deemed notification after
§122 (2) No. 1 AO: three days, four from 2025) and `Rechtsbehelfsfrist` (`:107`, one month after notification). It
implements Berlin's statutory holidays, including Women's Day since 2019 and the one-off days of 2020 and 2025
(`frist.go:43-66`).

- 59 non-test call sites in 9 packages use it: budget 2, cases 2, dunning 1, forecast 3, receivables 3, retention 1,
  shipments 28, tasks 6, tax 13.
- A second Berlin holiday list with its own Easter function lives in `internal/calendar/holidays.go:5-66` and has 11
  uses (workday classification, `classify.go`, `tools_workdays.go`).
- Month helpers are duplicated in `utilities/legal.go`, `cases/steps.go`, `permits/model.go` and
  `subscriptions/terms.go`.
- Time zones: an installation-wide location (`HOUSEHOLD_TZ`, default `Europe/Berlin`, `cmd/lifeholder/app.go:181`)
  used 43 times in the composition root, plus literals in `internal/calendar/holidays.go:6`,
  `internal/pipelines/module.go:60`, `internal/agent/schedules.go:23` and `web/src/ui/kit/dates.ts:11`.

What a second and third country need (ADR 0004 §2):

- **NL**: the Algemene termijnenwet rolls a statutory term that ends on a Saturday, Sunday or general holiday to the
  next working day, keeps at least two working days for terms of three days or more, and does not apply to terms over
  three months. Some days count as holidays **for deadlines but are not days off**: the decreed "gelijkstelling" days
  (2026-01-02, 2026-05-15, 2027-05-07, 2028-04-28, 2028-05-26) and 5 May in years when it is not a day off. An
  objection (bezwaar) runs six weeks from the day after the date on the decision; there is no deemed-receipt rule.
- **AT/BE**: when a letter counts as served depends on the delivery channel (registered or plain post). Belgium has
  three languages and regional holidays that are not days off.

## Decision

### 1. Interfaces

As implemented in R-1 (`internal/platform/region`, `sdk/region` once F7 aliases it). Days are calendar days as UTC
midnight in a `time.Time`, the form `frist` and the DATE columns already use, so no call site converts.

```go
package region

type Purpose int

const (
	ForWork     Purpose = iota // paydays, office days, budget period edges
	ForDeadline                // statutory and procedural deadlines
)

type Source struct{ Label, URL string; Verified bool; Checked string } // catalog.Source once K4 adds it

type Holiday struct {
	Date     time.Time // UTC midnight
	Key      string    // catalogue key, stable across years
	Name     string    // in the region's legal language; UI shows it as is
	Work     bool      // a day off
	Deadline bool      // counts for deadline rolling (NL 2026-01-02: Work=false, Deadline=true)
	Note     string
	Source   Source
}

type Calendar interface {
	Code() string               // "DE-BE", "NL", "NEUTRAL"
	Location() *time.Location   // the household's time zone wins when set (WithLocation)
	Holidays(year int) []Holiday
	IsHoliday(d time.Time, p Purpose) bool
	IsWorkday(d time.Time, p Purpose) bool
	NextWorkday(d time.Time, p Purpose) time.Time
}

type TermKind int

const (Statutory TermKind = iota; Contractual; Tax; Procedural)

type Duration struct{ Days, Weeks, Months, Years int }

type Term struct {
	Kind   TermKind
	Length Duration // NL does not roll terms over three months
}

type Channel int

const (ChannelPost Channel = iota; ChannelRegistered; ChannelElectronic; ChannelHanded)

type AppealKind string // pack vocabulary: "de:einspruch", "de:widerspruch", "nl:bezwaar"

type AppealKindSpec struct {
	Kind      AppealKind
	Name      string   // legal term ("Einspruch")
	LabelKey  string   // UI label
	Term      Term     // from the day the decision counts as served
	Citation  Source
	Documents []string // document types whose notices it answers
}

type DeadlineRules interface {
	AddMonths(d time.Time, n int) time.Time                                  // DE §188 BGB
	Roll(start, end time.Time, t Term) time.Time                             // DE §193 BGB / §108 (3) AO; NL Atw incl. the 2-day minimum
	Served(issued time.Time, ch Channel) time.Time                           // DE +4 days from 2025; NL the date itself
	Appeal(kind AppealKind, issued time.Time, ch Channel) (Deadline, bool)   // false: no such kind in this region
	AppealKinds() []AppealKindSpec
}

type Deadline struct {
	Served, Due time.Time
	Citation    Source
}

// Resolver returns the calendar and rules of the caller's household (households.region, ADR 0004).
type Resolver interface {
	For(ctx context.Context, sc scope.Scope) (Calendar, DeadlineRules)
}

// Region is what an implementation registers; Country groups a country's regions with its default.
type Region struct {
	Code, Country, Name string
	Calendar            Calendar
	Rules               DeadlineRules
}

func Register(c Country)                                  // in the implementation's init; K4: the pack Registrar
func Lookup(code string) (Region, bool)                   // a registered region, or NEUTRAL
func CountryDefault(country string) (Region, bool)        // "DE" -> DE-BE
func Default() Region                                     // the only registered country's default, else Neutral()
func Neutral() Region
func Resolve(ctx context.Context, r Resolver, sc scope.Scope) (Calendar, DeadlineRules) // nil r: Default()
func Fixed(r Region) Resolver
func Household(settings HouseholdSettings, logger *slog.Logger) Resolver // household region and zone; a bare country code
                                                                          // or an unknown region of a registered country:
                                                                          // CountryDefault; else Default()
func WithLocation(c Calendar, loc *time.Location) Calendar
```

The caller picks the purpose: payday rolling in `budget/period.go` is `ForWork`; tax, dunning and appeal deadlines are
`ForDeadline`.

**As built in K4 (wave 2).** `Source` is `catalog.Source` (ADR 0004 §3), and `HolidayCatalog` is the catalogue kind
`holidays` (`HolidaysKind`: the common envelope and entry fields, every entry with a source, unique keys, a zone
name; the zone itself loads at the calendar's first use as before, and `pack.Enable` asks every region for it, so a
zone the binary does not know stops the start without loading zones in package initialisers, which may run before
`time/tzdata`). The registry knows *registered* and *enabled* countries: `Register` (now also `RegisterCountry`,
returning the error) accepts a second registration of the same country with the same regions as a no-op, and `Enable`
(called by `pack.Enable`) makes `Lookup`, `CountryDefault`, `Countries`, `Codes` and `Default` answer only for the
enabled packs' countries; before any `Enable` every registered country counts (tests, tools), `EnableAll` restores
that, `Registered` lists all. `Household` gives a region of a country without an enabled pack the neutral region
(ADR 0004 §4) instead of the installation default, and reports a static setting once per household and code; a failed
read still gets the installation default.

### 2. Holidays are data, deadline law is code

- Holidays live in pack catalogues (`packs/<id>/data/holidays/*.yaml`): fixed dates, Easter offsets, region filters,
  validity periods, one-off days, the `work`/`deadline` flags and a source. One Easter implementation remains in the
  platform.
- Deadline law (rolling, served, appeal) is Go in each pack's `region/` package. The German implementation is today's
  `frist` code, parameterised by Land.
- **DE-BE equals today's behaviour.** The other fifteen Länder ship their statutory holidays with
  `verified: false` until checked against the Länder holiday laws. DE-BE adds one day the old calendar lacked, the
  one-off holiday of Saturday 17 June 2028 (Berlin law of 10 July 2024, GVBl. S. 460), which changes no working day
  and no deadline; it ships `verified: false` as a new value.
- Until the catalogue loader exists (K4), the German files are JSON under `internal/platform/region/de/data/holidays/`
  (one file per Land, the envelope of ADR 0004 §3; YAML reads them unchanged) and the engine is
  `region.ParseHolidayCatalog` / `NewCatalogCalendar`. Rules: a fixed `date`, an `easter` offset, a one-off `on`, a
  `weekday` `on_or_after` a day (Buß- und Bettag), each with `valid_from`/`valid_to`.
- A holiday of only some municipalities (Mariä Himmelfahrt in Bavaria, Fronleichnam in parts of Saxony and Thuringia,
  the Augsburg Friedensfest) is listed with `work: false, deadline: false`: a deadline is never extended by a
  holiday that may not apply at the place in question. History before 1995 (Buß- und Bettag outside Saxony) and the
  one-off Reformationstag of 2017 are not modelled.
- **A neutral calendar** (weekends only, `Served` = issue date, no appeal kinds) is the default for households without
  an enabled pack.

### 3. Strangler path

1. **R-1:** `internal/platform/region` with the interfaces, the neutral calendar and the German implementation (frist's
   bodies moved, its tests moved along). `frist`'s exported functions become one-line delegates to the DE-BE
   calendar; no call site changes. An archtest rule forbids new imports of `frist`
   (`internal/archtest/frist_imports_test.go`, which also keeps modules off `region/de`: they ask a `Resolver`).
   **Parity test** (`region/de/parity_test.go`, against frozen copies of the old code): for every day from 1990 to
   2100 the DE-BE calendar equals `frist.IsHoliday`, `IsWorkday` and `NextWorkday` for both purposes, and
   `calendar.BerlinHolidays` day for day and name for name (`IsHoliday` and `BerlinHolidays` differ only by Saturday
   2028-06-17, see §2); for every issue day 2020-2035 `Served` and `Appeal` (both kinds) equal `Bekanntgabe` and
   `Rechtsbehelfsfrist`. `frist`'s own `TestDelegates` pins each delegate to DE-BE with its purpose, channel and
   appeal kind, so frist itself equals its old code.
2. **R-2:** `calendar.BerlinHolidays` and `calendar.Berlin` delegate; the duplicate Easter function goes.
3. **R-3, one change per module:** each of the nine packages takes an optional `region.Resolver` in its existing
   dependencies (nil = the installation default, which is DE-BE today, so behaviour is unchanged until the root wires
   the household resolver) and replaces its `frist` calls by `cal, rules := region.Resolve(ctx, deps.Regions, sc)`
   (nil-safe; `deps.Regions.For` would panic on the unset resolver).
   *Tax as built (T2):* `tax.Deps.Regions`, `Service.DeadlineRules` and the rules on the snapshot; the pure date
   functions take the `DeadlineRules` (`DeadlinesWith`, `MoreDeadlinesWith`, `NoticeFromParsed`, `ParseElsterNotice`,
   `ExpectedPayments`, `PrepaymentPlan`), a statutory date rolls with `Roll(d, d, Term{Kind: Tax})`, a term with
   `Roll(start, AddMonths(start, n), …)`, and the month counts that never roll (§556 BGB, §240 AO) use
   `region.AddMonthsClamped`. `tax.Deadlines(year)` and `MoreDeadlines(year)` stay with the default rules for the
   composition root's `taxUpcoming` until it passes a household's.
4. **R-4a (before a second country ships):** the literal zones read the installation zone, and the installation
   zone's default comes from the enabled pack instead of `Europe/Berlin`, so an installation of another country is
   correct without configuration. **R-4b (with per-household gating, ADR 0004 §4):** the 43 uses of the
   installation-wide location in the composition root move to the household's zone; `HOUSEHOLD_TZ` stays as the
   installation default.
5. **R-5:** delete `frist` and the duplicate calendar holidays when they have no callers; move the German
   implementation and data from the platform into `packs/de/region` once the pack registry exists.
   *Deletion as built (K5):* `frist` and `calendar.BerlinHolidays` are gone. The calendar module's workday
   classification and `plan_workdays` skip the days off (`ForWork`) of a region calendar, `Classifier.Calendar`;
   the module has no resolver yet (its R-3 step needs `Regions` in its `Deps`; the roadmap gives it to K10), so
   both use the installation default, DE-BE for every existing installation. `calendar.Berlin` is the literal `Europe/Berlin` again (R-4a),
   so no module imports `region/de`: the archtest rule allows it only in the composition root and keeps `frist`
   deleted. The parity test runs against recorded vectors (`packs/de/region/testdata/parity` since K4: Berlin's holidays
   1990-2100 with their names, `Served` and `Due` of every issue day 2020-2035, month addition from the month
   edges of 2000, 2027, 2028 and 2100), recorded from the frozen copies and checked against them before those
   were removed.
   *As built (K4):* the implementation is `packs/de/region` (package `region`, the port imported as `port`), the data
   `packs/de/data/holidays/DE-*.yaml`; the pack contributes the Länder through `Registrar.Region`. The parity and
   Länder tests moved with it. `internal/platform/region/de` is a deprecated alias (same names, its `init` registering the
   same regions) until the region tests of nine modules (and calendar's) stop importing it; frist is gone and calendar no longer
   imports it (K5). R-4a: pipelines and agent
   schedules read the installation zone (pipelines' nil zone and a clock in `Local` fall back to `region.Default()`'s);
   `HOUSEHOLD_TZ`'s default from the enabled pack is K4's root request to F4.

### 4. The Netherlands

- Deadline holidays (Atw art. 3): New Year, Easter Monday, Whit Monday, both Christmas days, Ascension, King's Day
  (26 April when the 27th is a Sunday), 5 May every year, Good Friday as equated, plus the gelijkstelling days
  2026-2028 listed above, as data with the law and the decree as sources.
- Days off: no Dutch law makes these days off; collective agreements decide. The pack sets `work: true` for the
  commonly observed ones and `work: false` for Liberation Day outside lustrum years and for Good Friday, all
  `verified: false` `[V]`.
- `Roll` applies the two-working-day minimum and the exclusions (terms over three months, hour terms, taxes payable on
  declaration); `Served` returns the issue date; `Appeal` for `nl:bezwaar` is six weeks from the day after the date on
  the decision, rolled.
- Default zone `Europe/Amsterdam`.

*As built (NL-0, wave 5):* `packs/nl/region` over `packs/nl/data/holidays/NL.yaml`. The holiday rules of the engine
have no "if Sunday" form, so King's Day is a fixed 27 April; on the Sunday years it is celebrated on Saturday 26 April,
a weekend day either way, so no working day and no deadline changes (only the list shows the 27th). The lustrum days
off of 5 May are not modelled. `Roll` does not roll tax terms (`region.Tax`: the filing date, afdrachtbelastingen) or
contractual terms (the Atw governs statutory terms; [V]); art. 4 is the term's declared length (more than 90 days,
twelve weeks, three months, or any years) or an end later than three months after the start; art. 2 counts the days
after the start up to the end. `Served` is the issue date for every channel. Vectors: `packs/nl/region/nl_test.go`
(the research's, plus art. 2 over King's Day and Ascension, art. 4 at three and four months).

## Consequences

- One deadline API for every country; German behaviour is pinned by a parity test over a century of days.
- Modules state *why* they ask (work or deadline), which the Dutch law needs and which documents intent for German
  code too.
- A German household outside Berlin gets its Land's holidays once its region is set, instead of Berlin's.
- During the transition modules use the installation default calendar; behaviour changes only when the household
  resolver is wired, and then only for households whose region differs.

## Alternatives considered

- **A third-party holiday library.** It would not contain deadline law (gelijkstelling days, deemed receipt, the
  two-working-day rule), and its data would lack the source and verification fields the packs require.
- **An NL package next to `frist`.** Two APIs forever, and every module would branch per country.
- **A single holiday kind.** Breaks Dutch deadlines: a gelijkstelling day is a working day for payroll and office
  days but extends a statutory term.
- **An installation-wide region.** A German household outside Berlin, or a second country on one installation, would
  get wrong deadlines.
