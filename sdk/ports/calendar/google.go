package calendar

import (
	"context"
	"time"

	"golang.org/x/oauth2"
)

// Client is the slice of the Calendar v3 API lifeholder uses: read the primary calendar
// (calendar.events.readonly) and manage only its own "Lifeholder" calendar (calendar.app.created).
type Client interface {
	// Events returns one page of events. With a sync token only changes since then come back
	// (cancelled ones included); ErrSyncTokenExpired means a full sync is needed.
	Events(ctx context.Context, calendarID, syncToken, pageToken string) (EventsPage, error)
	CreateCalendar(ctx context.Context, summary, timeZone string) (string, error)
	// FindEvent looks an event up by its private "lhId" property (idempotent writes).
	FindEvent(ctx context.Context, calendarID, lhID string) (eventID string, found bool, err error)
	InsertEvent(ctx context.Context, calendarID string, e NewEvent) (string, error)
	// DeleteEvent deletes an event; one that is already gone is not an error.
	DeleteEvent(ctx context.Context, calendarID, eventID string) error
}

// EventsPage is one page of Events.
type EventsPage struct {
	Events        []Event
	NextPageToken string
	NextSyncToken string // set on the last page
}

// NewEvent is an all-day event lifeholder writes into its own calendar.
type NewEvent struct {
	LHID        string // idempotency key, stored as a private extended property
	Summary     string
	Description string
	Start       time.Time // date
	End         time.Time // date, exclusive
}

// ClientFactory builds a Client for one person's token source.
type ClientFactory interface {
	Client(ctx context.Context, ts oauth2.TokenSource) (Client, error)
}

// EventsLink is a calendar API a plugin contributes (the gcalendar plugin); the module takes one at
// most.
type EventsLink struct {
	Provider string
	Clients  ClientFactory
}
