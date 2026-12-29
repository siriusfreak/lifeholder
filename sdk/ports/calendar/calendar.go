package calendar

import (
	"errors"
	"time"
)

const (
	SourceHiBob Source = "hibob" // HiBob time off: the calendar feed or an export (§9.73)
)

// Errors.
var (
	ErrNotConnected     = errors.New("calendar: Google account not connected with calendar access")
	ErrNeedsReauth      = errors.New("calendar: Google access was revoked, connect again")
	ErrSyncTokenExpired = errors.New("calendar: sync token expired")
	ErrInvalid          = errors.New("calendar: invalid input")
)

// Kind classifies one day.
type Kind string

const (
	KindOffice       Kind = "office"
	KindHomeOffice   Kind = "home_office"
	KindBusinessTrip Kind = "business_trip"
	KindVacation     Kind = "vacation"
	KindSick         Kind = "sick"
	KindHoliday      Kind = "holiday"
	KindWeekend      Kind = "weekend"
	// KindOff is a day the person did not work for another reason (not employed, parental leave);
	// only set by hand.
	KindOff Kind = "off"
)

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	switch k {
	case KindOffice, KindHomeOffice, KindBusinessTrip, KindVacation, KindSick, KindHoliday, KindWeekend, KindOff:
		return true
	}
	return false
}

// Source says why a day got its kind.
type Source string

// Event is a calendar event as stored locally.
type Event struct {
	ID              string
	Status          string // confirmed | tentative | cancelled
	Summary         string
	Location        string
	EventType       string // default | workingLocation | outOfOffice | focusTime | ...
	WorkingLocation string // homeOffice | officeLocation | customLocation | ""
	AllDay          bool
	// StartDate and EndDate are Berlin days, EndDate exclusive.
	StartDate, EndDate time.Time
	StartAt, EndAt     *time.Time
	// Kind is set on imported evidence (§9.73): the day kind it marks, whatever its title says.
	Kind Kind
	// Source is where the event comes from: "" for the calendar, SourceMail or SourceHiBob.
	Source Source
}
