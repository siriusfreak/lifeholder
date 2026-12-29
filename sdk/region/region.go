package region

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// Purpose is why a caller asks whether a day is a working day. The caller picks it: payday
// rolling and office days are ForWork; tax, dunning and appeal deadlines are ForDeadline.
type Purpose int

const (
	ForWork     Purpose = iota // paydays, office days, budget period edges
	ForDeadline                // statutory and procedural deadlines
)

func (p Purpose) String() string {
	switch p {
	case ForWork:
		return "work"
	case ForDeadline:
		return "deadline"
	}
	return "unknown"
}

// Source is where a value comes from: a citation the UI can link, and whether it was checked
// against that source (verified needs a URL and the day it was checked). It is the catalogue's
// source type (ADR 0004 §3), which generalises the tax parameter source (internal/tax/params.go).
type Source = catalog.Source

// Holiday is one public holiday of a region on one date.
type Holiday struct {
	Date time.Time // UTC midnight
	Key  string    // catalogue key ("neujahr"), stable across years
	Name string    // in the region's legal language; the UI shows it as is
	// Work: the day is a day off, so it is not a working day ForWork.
	Work bool
	// Deadline: the day counts for deadline rolling, so it is not a working day ForDeadline (NL
	// 2026-01-02 is Deadline but not Work).
	Deadline bool
	Note     string // where it applies when not in the whole region, and similar remarks
	Source   Source
}

// Counts reports whether h makes its date a non-working day for p.
func (h Holiday) Counts(p Purpose) bool {
	if p == ForDeadline {
		return h.Deadline
	}
	return h.Work
}

// Calendar is a region's legal calendar.
type Calendar interface {
	// Code is the region code: ISO 3166-2 ("DE-BE"), a country without regions ("NL"), or
	// "NEUTRAL".
	Code() string
	// Location is the region's time zone; the household's own zone wins when it has one
	// (WithLocation).
	Location() *time.Location
	// Holidays lists the holidays of year by date (two on one date are both listed, in catalogue
	// order).
	Holidays(year int) []Holiday
	// IsHoliday reports whether the day of d is a holiday that counts for p.
	IsHoliday(d time.Time, p Purpose) bool
	// IsWorkday reports whether the day of d is neither a weekend day nor a holiday counting for p.
	IsWorkday(d time.Time, p Purpose) bool
	// NextWorkday returns the day of d, or the next working day for p when it is none.
	NextWorkday(d time.Time, p Purpose) time.Time
}

// TermKind is the legal nature of a term; some countries roll only some kinds (NL: the Algemene
// termijnenwet does not apply to every term).
type TermKind int

const (
	Statutory TermKind = iota
	Contractual
	Tax
	Procedural
)

// Duration is a term's length in calendar units; the fields add up (1 month and 2 weeks).
type Duration struct {
	Days, Weeks, Months, Years int
}

// Term is a period the law or a contract sets.
type Term struct {
	Kind   TermKind
	Length Duration // NL does not roll terms over three months
}

// Channel is how a decision or letter reached its addressee; when it counts as served depends on
// it in some countries (AT, BE).
type Channel int

const (
	ChannelPost Channel = iota
	ChannelRegistered
	ChannelElectronic
	ChannelHanded
)

func (c Channel) String() string {
	switch c {
	case ChannelPost:
		return "post"
	case ChannelRegistered:
		return "registered"
	case ChannelElectronic:
		return "electronic"
	case ChannelHanded:
		return "handed"
	}
	return "unknown"
}

// AppealKind is a pack vocabulary value naming a legal remedy against a decision:
// "de:einspruch", "de:widerspruch", "nl:bezwaar".
type AppealKind string

// AppealKindSpec describes one appeal kind of a region.
type AppealKindSpec struct {
	Kind     AppealKind
	Name     string // the legal term in the region's legal language ("Einspruch")
	LabelKey string // text key of its label in the UI's locale
	Term     Term   // from the day the decision counts as served
	Citation Source
	// Documents are the document types (documents.doc_type) whose notices this appeal usually
	// answers; empty when only the notice's own instructions tell.
	Documents []string
}

// Deadline is an appeal's dates: when the decision counts as served, and the last day to appeal.
type Deadline struct {
	Served, Due time.Time
	Citation    Source
}

// DeadlineRules is a region's deadline law.
type DeadlineRules interface {
	// AddMonths adds n calendar months (DE §188 Abs. 2, 3 BGB: the same day number, or the last
	// day of a shorter month).
	AddMonths(d time.Time, n int) time.Time
	// Roll returns the day a term that started on start and nominally ends on end really ends (DE
	// §193 BGB, §108 Abs. 3 AO: off weekends and holidays; NL Algemene termijnenwet with its
	// two-working-day minimum).
	Roll(start, end time.Time, t Term) time.Time
	// Served is the day a decision issued (dated, posted) on issued counts as served through ch.
	Served(issued time.Time, ch Channel) time.Time
	// Appeal returns the deadline of an appeal of kind against a decision issued on issued; false
	// when the region has no such appeal kind.
	Appeal(kind AppealKind, issued time.Time, ch Channel) (Deadline, bool)
	// AppealKinds lists the region's appeal kinds.
	AppealKinds() []AppealKindSpec
}

// Region is one region's calendar and deadline rules, as an implementation registers it.
type Region struct {
	Code     string // as Calendar.Code
	Country  string // ISO 3166-1 alpha-2; "" for the neutral region
	Name     string // "Berlin"
	Calendar Calendar
	Rules    DeadlineRules
}

// Day returns the calendar day of t (in t's own location) as UTC midnight.
func Day(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// AddMonthsClamped adds n calendar months to the day of d, keeping its day number or taking the
// last day of the target month when that is shorter (31 January + 1 month = 28/29 February, not
// Go's overflow into March). It is the month arithmetic of §188 Abs. 2, 3 BGB and of most other
// legal systems; implementations of DeadlineRules.AddMonths use it.
func AddMonthsClamped(d time.Time, n int) time.Time {
	d = Day(d)
	first := time.Date(d.Year(), d.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	return time.Date(first.Year(), first.Month(), min(d.Day(), last), 0, 0, 0, 0, time.UTC)
}

// AddDuration adds l to the day of d: years and months through addMonths (a DeadlineRules'
// AddMonths), then weeks and days.
func AddDuration(d time.Time, l Duration, addMonths func(time.Time, int) time.Time) time.Time {
	d = Day(d)
	if n := 12*l.Years + l.Months; n != 0 {
		d = addMonths(d, n)
	}
	if n := 7*l.Weeks + l.Days; n != 0 {
		d = d.AddDate(0, 0, n)
	}
	return d
}

// isWeekend reports whether d is a Saturday or a Sunday; every calendar here has that weekend.
func isWeekend(d time.Time) bool {
	wd := d.Weekday()
	return wd == time.Saturday || wd == time.Sunday
}
