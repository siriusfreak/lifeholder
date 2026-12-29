package region

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// HolidayCatalog is one region's holiday catalogue: the envelope of ADR 0004 §3 (catalog, schema,
// version, a source for every entry without its own, entries) with the region it describes, around
// the rules that produce its holidays. Packs keep one YAML file per region in
// packs/<id>/data/holidays/ and load it with ParseHolidayCatalog (HolidaysKind, the catalogue kind
// "holidays" this package declares); a broken file stops the binary naming the file and the entry.
// JSON is YAML, so a JSON file reads the same.
type HolidayCatalog struct {
	catalog.Header `yaml:",inline"`
	Region         string        `json:"region" yaml:"region"`     // "DE-BE"
	Country        string        `json:"country" yaml:"country"`   // "DE"
	Name           string        `json:"name" yaml:"name"`         // "Berlin"
	TimeZone       string        `json:"timezone" yaml:"timezone"` // IANA zone of the region
	Entries        []HolidayRule `json:"entries" yaml:"entries"`
}

// CatalogEntries lists the entries' common fields (catalog.Doc).
func (c *HolidayCatalog) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(c.Entries) }

// HolidayRule is one holiday as data. Exactly one of Date, Easter, On and Weekday says when it
// falls; the entry's ValidFrom and ValidTo bound the days it applies to.
type HolidayRule struct {
	// Entry: Key (unique in the file), ValidFrom, ValidTo, Status (the law's state, independent of
	// Source.Verified, which is our checking) and Source (else the file's).
	catalog.Entry `yaml:",inline"`
	Name          string `json:"name" yaml:"name"` // legal-language name
	// Date is a fixed day of every year, "MM-DD".
	Date string `json:"date,omitempty" yaml:"date,omitempty"`
	// Easter is an offset in days from Easter Sunday (-2 Good Friday, 1 Easter Monday).
	Easter *int `json:"easter,omitempty" yaml:"easter,omitempty"`
	// On is a one-off day, "YYYY-MM-DD".
	On string `json:"on,omitempty" yaml:"on,omitempty"`
	// Weekday with OnOrAfter ("MM-DD") is the first such weekday on or after that day of every
	// year (Buß- und Bettag: the Wednesday on or after 16 November).
	Weekday   string `json:"weekday,omitempty" yaml:"weekday,omitempty"`
	OnOrAfter string `json:"on_or_after,omitempty" yaml:"on_or_after,omitempty"`
	// Work and Deadline are the flags of Holiday; both default to true.
	Work     *bool  `json:"work,omitempty" yaml:"work,omitempty"`
	Deadline *bool  `json:"deadline,omitempty" yaml:"deadline,omitempty"`
	Note     string `json:"note,omitempty" yaml:"note,omitempty"`
}

// Statuses of a catalogue entry (catalog.StatusProposal, ...).
const (
	StatusProposal    = catalog.StatusProposal
	StatusProvisional = catalog.StatusProvisional
	StatusFinal       = catalog.StatusFinal
)

// HolidaysKind is the catalogue kind "holidays" (schema 1): every entry has a source, keys are
// unique in a file, and the region, its country, name and time zone name are checked with the
// rules.
var HolidaysKind = catalog.Kind[HolidayCatalog, *HolidayCatalog]{
	ID: "holidays", Schema: 1, RequireSource: true, UniqueKeys: true, Check: (*HolidayCatalog).check,
}

func init() { catalog.Declare(HolidaysKind) }

var (
	reRegion  = regexp.MustCompile(`^[A-Z]{2}(-[A-Z0-9]{1,3})?$`)
	reCountry = regexp.MustCompile(`^[A-Z]{2}$`)
	weekdays  = map[string]time.Weekday{
		"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday, "wednesday": time.Wednesday,
		"thursday": time.Thursday, "friday": time.Friday, "saturday": time.Saturday,
	}
)

// ParseHolidayCatalog decodes and validates one catalogue file (YAML, or JSON); name is the file's
// name, which every error starts with.
func ParseHolidayCatalog(name string, data []byte) (*HolidayCatalog, error) {
	return HolidaysKind.Parse(name, data)
}

// Validate checks the catalogue (ADR 0004 §9): the envelope, unique keys, one date rule per entry,
// real dates, ordered validity, a source for every entry, a URL and a checked day for every
// verified one, and a time zone name.
func (c *HolidayCatalog) Validate() error { return HolidaysKind.Validate(c) }

// check is the holidays kind's own part of Validate, after the common checks of every catalogue.
func (c *HolidayCatalog) check() error {
	var errs []error
	if !reRegion.MatchString(c.Region) {
		errs = append(errs, fmt.Errorf("region %q is not an ISO 3166 code", c.Region))
	}
	if !reCountry.MatchString(c.Country) || (c.Region != c.Country && !strings.HasPrefix(c.Region, c.Country+"-")) {
		errs = append(errs, fmt.Errorf("country %q does not match region %q", c.Country, c.Region))
	}
	if c.Name == "" {
		errs = append(errs, errors.New("name is empty"))
	}
	// The zone is loaded when the calendar is first asked for it, not here: catalogues are parsed
	// in package initialisers, which may run before time/tzdata registers the embedded zone
	// database. The pack registry loads it when it enables the pack (a bad zone stops the start).
	if c.TimeZone == "" {
		errs = append(errs, errors.New("timezone is empty"))
	} else if c.TimeZone == "Local" {
		errs = append(errs, errors.New(`timezone "Local" names no zone: give the IANA name`))
	}
	for i, e := range c.Entries {
		if _, err := compileRule(e, c.Source); err != nil {
			label := e.Key
			if label == "" {
				label = fmt.Sprintf("#%d", i+1)
			}
			errs = append(errs, fmt.Errorf("entry %q: %w", label, err))
		}
	}
	return errors.Join(errs...)
}

// parseMonthDay reads "MM-DD" of a day every year has (not 29 February).
func parseMonthDay(s string) (time.Month, int, error) {
	t, err := time.Parse("01-02", s)
	if err != nil || len(s) != 5 || (t.Month() == time.February && t.Day() == 29) {
		return 0, 0, fmt.Errorf("%q is not a day of every year MM-DD", s)
	}
	return t.Month(), t.Day(), nil
}

type ruleKind int

const (
	ruleFixed ruleKind = iota
	ruleEaster
	ruleOnce
	ruleWeekday
)

// compiledRule is a HolidayRule ready to produce dates.
type compiledRule struct {
	kind     ruleKind
	month    time.Month
	day      int
	offset   int
	once     time.Time
	weekday  time.Weekday
	from, to time.Time // zero: unbounded
	holiday  Holiday   // without Date
}

// compileRule turns a rule into a compiledRule. The common checks of every catalogue entry (key,
// validity, status, source: catalog.Kind) have passed when it runs from Validate; it checks what is
// particular to holidays.
func compileRule(e HolidayRule, fileSource *Source) (compiledRule, error) {
	r := compiledRule{}
	if e.Name == "" {
		return r, errors.New("name is empty")
	}
	n := 0
	var err error
	if e.Date != "" {
		n++
		r.kind = ruleFixed
		if r.month, r.day, err = parseMonthDay(e.Date); err != nil {
			return r, fmt.Errorf("date: %w", err)
		}
	}
	if e.Easter != nil {
		n++
		r.kind, r.offset = ruleEaster, *e.Easter
		if r.offset < -70 || r.offset > 70 {
			return r, fmt.Errorf("easter offset %d is out of range", r.offset)
		}
	}
	if e.On != "" {
		n++
		r.kind = ruleOnce
		if r.once, err = catalog.ParseDay(e.On); err != nil {
			return r, fmt.Errorf("on: %w", err)
		}
		if e.ValidFrom != "" || e.ValidTo != "" {
			return r, errors.New("a one-off day has no validity")
		}
	}
	if e.Weekday != "" || e.OnOrAfter != "" {
		n++
		r.kind = ruleWeekday
		wd, ok := weekdays[e.Weekday]
		if !ok {
			return r, fmt.Errorf("weekday %q is not an English weekday name", e.Weekday)
		}
		r.weekday = wd
		if r.month, r.day, err = parseMonthDay(e.OnOrAfter); err != nil {
			return r, fmt.Errorf("on_or_after: %w", err)
		}
	}
	if n != 1 {
		return r, errors.New("needs exactly one of date, easter, on, weekday")
	}
	if e.ValidFrom != "" {
		if r.from, err = catalog.ParseDay(e.ValidFrom); err != nil {
			return r, fmt.Errorf("valid_from: %w", err)
		}
	}
	if e.ValidTo != "" {
		if r.to, err = catalog.ParseDay(e.ValidTo); err != nil {
			return r, fmt.Errorf("valid_to: %w", err)
		}
	}
	src := e.SourceOr(&catalog.Header{Source: fileSource})
	if src == nil {
		return r, errors.New("no source (neither the entry's nor the file's)")
	}
	r.holiday = Holiday{Key: e.Key, Name: e.Name, Work: e.Work == nil || *e.Work,
		Deadline: e.Deadline == nil || *e.Deadline, Note: e.Note, Source: *src}
	return r, nil
}

// date returns the rule's day in year, false when it has none that year.
func (r compiledRule) date(year int) (time.Time, bool) {
	var d time.Time
	switch r.kind {
	case ruleFixed:
		d = time.Date(year, r.month, r.day, 0, 0, 0, 0, time.UTC)
	case ruleEaster:
		d = Easter(year).AddDate(0, 0, r.offset)
	case ruleOnce:
		if r.once.Year() != year {
			return time.Time{}, false
		}
		d = r.once
	case ruleWeekday:
		d = time.Date(year, r.month, r.day, 0, 0, 0, 0, time.UTC)
		d = d.AddDate(0, 0, (int(r.weekday)-int(d.Weekday())+7)%7)
	}
	if (!r.from.IsZero() && d.Before(r.from)) || (!r.to.IsZero() && d.After(r.to)) {
		return time.Time{}, false
	}
	return d, true
}

// NewCatalogCalendar returns the calendar of a validated catalogue: Saturdays, Sundays and the
// catalogue's holidays are not working days.
func NewCatalogCalendar(c *HolidayCatalog) (Calendar, error) {
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", c.Region, err)
	}
	cal := &catalogCalendar{code: c.Region}
	for _, e := range c.Entries {
		r, _ := compileRule(e, c.Source) // validated above
		cal.rules = append(cal.rules, r)
	}
	tz := c.TimeZone
	cal.loc = sync.OnceValue(func() *time.Location {
		loc, err := time.LoadLocation(tz)
		if err != nil {
			panic(fmt.Sprintf("region %s: time zone %q: %v (tzdata is in the image and in the Go distribution)", c.Region, tz, err))
		}
		return loc
	})
	return cal, nil
}

type catalogCalendar struct {
	code  string
	loc   func() *time.Location
	rules []compiledRule
	years sync.Map // int → *yearHolidays
}

type yearHolidays struct {
	list     []Holiday
	work     map[time.Time]bool
	deadline map[time.Time]bool
}

// Years outside this range are computed on every call instead of cached.
const cacheFrom, cacheTo = 1900, 2200

func (c *catalogCalendar) year(y int) *yearHolidays {
	if v, ok := c.years.Load(y); ok {
		return v.(*yearHolidays)
	}
	yh := &yearHolidays{work: map[time.Time]bool{}, deadline: map[time.Time]bool{}}
	for _, r := range c.rules {
		d, ok := r.date(y)
		if !ok {
			continue
		}
		h := r.holiday
		h.Date = d
		yh.list = append(yh.list, h)
		if h.Work {
			yh.work[d] = true
		}
		if h.Deadline {
			yh.deadline[d] = true
		}
	}
	slices.SortStableFunc(yh.list, func(a, b Holiday) int { return a.Date.Compare(b.Date) })
	if y >= cacheFrom && y <= cacheTo {
		v, _ := c.years.LoadOrStore(y, yh)
		return v.(*yearHolidays)
	}
	return yh
}

func (c *catalogCalendar) Code() string             { return c.code }
func (c *catalogCalendar) Location() *time.Location { return c.loc() }

func (c *catalogCalendar) Holidays(year int) []Holiday { return slices.Clone(c.year(year).list) }

func (c *catalogCalendar) IsHoliday(d time.Time, p Purpose) bool {
	d = Day(d)
	yh := c.year(d.Year())
	if p == ForDeadline {
		return yh.deadline[d]
	}
	return yh.work[d]
}

func (c *catalogCalendar) IsWorkday(d time.Time, p Purpose) bool {
	d = Day(d)
	return !isWeekend(d) && !c.IsHoliday(d, p)
}

func (c *catalogCalendar) NextWorkday(d time.Time, p Purpose) time.Time {
	d = Day(d)
	for !c.IsWorkday(d, p) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}
