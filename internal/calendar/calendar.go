package calendar

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SettingsSubjectKind is the subject of settings / sync events.
const SettingsSubjectKind = "calendar_settings"

// WorkdaySubjectKind is the subject of day corrections.
const WorkdaySubjectKind = "workday"

// PrimaryCalendar is the person's main calendar in the Calendar API.
const PrimaryCalendar = "primary"

// LifeholderCalendarName is the app-created calendar deadlines and tasks go into.
const LifeholderCalendarName = "Lifeholder"

// TokenProvider hands out a Google token source with the calendar scopes (calendar.events.readonly
// and calendar.app.created) for the person in s. The mail module owns the Google connection;
// MailTokens adapts its port and maps its errors onto ErrNotConnected and ErrNeedsReauth.
type TokenProvider interface {
	TokenSource(ctx context.Context, s scope.Scope) (oauth2.TokenSource, error)
}

// Status is the sync state shown in Settings.
type Status string

const (
	StatusPending      Status = "pending"
	StatusOK           Status = "ok"
	StatusNotConnected Status = "not_connected"
	StatusNeedsReauth  Status = "needs_reauth"
	StatusError        Status = "error"
)

// Connection is whether the Google connection currently grants calendar access.
type Connection string

const (
	ConnectionConnected    Connection = "connected"
	ConnectionNotConnected Connection = "not_connected"
	ConnectionNeedsReauth  Connection = "needs_reauth"
)

// Settings is the person's calendar configuration and sync state.
type Settings struct {
	Configured         bool
	Enabled            bool
	OfficeDays         []time.Weekday
	CommuteKm          decimal.Decimal
	OfficeAddress      string
	NoOtherWorkplace   bool
	Status             Status
	LastSyncAt         *time.Time
	LastError          string
	LifeholderCalendar bool
	Connection         Connection
}

// SettingsInput is what the person edits.
type SettingsInput struct {
	Enabled          bool
	OfficeDays       []time.Weekday
	CommuteKm        decimal.Decimal
	OfficeAddress    string
	NoOtherWorkplace bool
}

const (
	SourceUser     Source = "user"     // the person's correction (workday_log)
	SourceCalendar Source = "calendar" // a marker in the calendar
	SourceRule     Source = "rule"     // weekend, public holiday
	SourceDefault  Source = "default"  // the configured office weekdays
	SourceMail     Source = "mail"     // the person's own mail: a coworking booking, a travel booking (§9.73)
)

// Day is one classified day.
type Day struct {
	Date   time.Time
	Kind   Kind
	Source Source
	// Reason is the matching event's summary, the holiday's name, or empty.
	Reason string
	// HomeOffice: the day earns the Homeoffice-Tagespauschale (§4 Abs. 5 Satz 1 Nr. 6c EStG).
	HomeOffice bool
	// Conflict is ConflictOfficeHome / ConflictTripHome when the calendar shows both a trip and
	// home office for the day, else "".
	Conflict string
	// Away: the person was on a business trip that day counting for Verpflegungsmehraufwand (more
	// than 8 hours away, also a weekend inside a trip).
	Away bool
	// Continues: the trip goes on overnight into the next day (a multi-day trip event or the
	// person's own trip record); consecutive away days without it are separate one-day trips.
	Continues bool
	// Location is the trip event's location on an away day ("" when none), for the tax trips
	// register (destination and country of a business trip).
	Location string
}

// Errors.
var (
	ErrNotConfigured = errors.New("calendar: not configured")
	ErrNotFound      = errors.New("calendar: not found")
)
