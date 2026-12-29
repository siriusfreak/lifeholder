// Package calendar is calendar's published port: workday statistics and trips, the time-off
// sources' extension point (TimeOffSource), the kit of time-off readers and session adapters, and
// the calendar API a plugin contributes (EventsLink).
//
// What other modules may import from calendar (§9.7): the tax module reads how many
// days a person worked in the office and at home (Entfernungspauschale, Homeoffice-Tagespauschale;
// rules R010/R011) without seeing the calendar itself.
//
// Its declarations moved here from internal/calendar/port (roadmap F10b), which aliases them for
// the module and the core.
//
// Stability: experimental
package calendar

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// WorkdayStats counts the caller's classified days of one year, from 1 January up to Through (the
// end of the year, or today for the current year). Days are Europe/Berlin days; weekends and Berlin
// public holidays are never work days. Calendars are private, so the stats are always the caller's
// own: each spouse's Anlage N is filled in their own scope.
type WorkdayStats struct {
	Year    int
	Through time.Time // last counted day (a date)
	// Configured is false when the person never saved calendar settings; the counts then follow the
	// defaults (every workday at home) and should not be used without asking.
	Configured bool
	OfficeDays int
	// HomeOfficeDays are the days that earn the Homeoffice-Tagespauschale (§4 Abs. 5 Satz 1 Nr. 6c
	// EStG), before the 210-day cap; tax applies the cap. With NoOtherWorkplace they include office
	// and trip days the person also worked at home.
	HomeOfficeDays   int
	BusinessTripDays int
	VacationDays     int
	SickDays         int
	HolidayDays      int // public holidays on weekdays
	OffDays          int // marked by hand as not working
	// DistanceKm is the configured one-way distance to the first workplace.
	DistanceKm decimal.Decimal
	// CommuteKm is OfficeDays × DistanceKm (the Entfernungspauschale's km base).
	CommuteKm decimal.Decimal
	// ConflictDays had both a trip (office or business trip) and home office in the calendar;
	// HomeOfficeDays already reflects how each was resolved.
	ConflictDays int
	// NoOtherWorkplace is the person's statement that no other workplace is permanently available.
	NoOtherWorkplace bool
	// Trips are the runs of consecutive business-trip days (Verpflegungsmehraufwand).
	Trips []Trip
	// Months are the per-month counts (index 0 = January): the tax module's Arbeitszimmer check
	// (§9.74) splits the year into months with and without a qualifying room.
	Months [12]MonthDays
}

// MonthDays is one month's office, home-office, business-trip, vacation and sick days.
type MonthDays struct {
	Office, HomeOffice, BusinessTrip int
	Vacation, Sick                   int
}

// Trip is one business trip: its first and last day (dates, inclusive), with the title and
// location of the calendar event that marks it ("" when none; private like the calendar). The tax
// trips register reads them for the destination and its country (Auslandspauschalen).
type Trip struct {
	From, To time.Time
	Summary  string
	Location string
	// Continues: the year's last day ended with an overnight stay, so the trip goes on into the next
	// year (Workdays cuts at 31.12; the tax trips register joins the two parts).
	Continues bool
}

// Days is the number of calendar days of the trip.
func (t Trip) Days() int { return int(t.To.Sub(t.From).Hours()/24) + 1 }

// Workdays is the read API.
type Workdays interface {
	WorkdayStats(ctx context.Context, s scope.Scope, year int) (WorkdayStats, error)
}
