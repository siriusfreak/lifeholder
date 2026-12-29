package gcalendar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	gcal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	calendar "github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

// Factory builds clients over google.golang.org/api/calendar/v3 (calendar.ClientFactory).
type Factory struct {
	HTTPClient *http.Client
	BaseURL    string // "" = Google; tests point it at an httptest server
}

// Client implements calendar.ClientFactory.
func (f Factory) Client(ctx context.Context, ts oauth2.TokenSource) (calendar.Client, error) {
	base := f.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: time.Minute}
	}
	hc := &http.Client{Timeout: base.Timeout, Transport: &oauth2.Transport{Source: ts, Base: base.Transport}}
	opts := []option.ClientOption{option.WithHTTPClient(hc)}
	if f.BaseURL != "" {
		opts = append(opts, option.WithEndpoint(strings.TrimSuffix(f.BaseURL, "/")+"/"))
	}
	svc, err := gcal.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("calendar: client: %w", err)
	}
	return &googleClient{svc: svc}, nil
}

type googleClient struct{ svc *gcal.Service }

const eventFields = "nextPageToken,nextSyncToken,items(id,status,summary,location,eventType,start,end,workingLocationProperties(type))"

func (c *googleClient) Events(ctx context.Context, calendarID, syncToken, pageToken string) (calendar.EventsPage, error) {
	call := c.svc.Events.List(calendarID).Context(ctx).SingleEvents(true).MaxResults(250).Fields(eventFields)
	if syncToken != "" {
		call = call.SyncToken(syncToken)
	}
	if pageToken != "" {
		call = call.PageToken(pageToken)
	}
	res, err := call.Do()
	if err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) && gerr.Code == http.StatusGone {
			return calendar.EventsPage{}, calendar.ErrSyncTokenExpired
		}
		return calendar.EventsPage{}, mapError(err)
	}
	out := calendar.EventsPage{NextPageToken: res.NextPageToken, NextSyncToken: res.NextSyncToken}
	for _, it := range res.Items {
		e, ok := toEvent(it)
		if ok {
			out.Events = append(out.Events, e)
		}
	}
	return out, nil
}

// toEvent converts an API event; ok is false for events without usable times (a cancelled
// event's tombstone keeps only its id and status, which is all a delete needs).
func toEvent(it *gcal.Event) (calendar.Event, bool) {
	e := calendar.Event{ID: it.Id, Status: it.Status, Summary: it.Summary, Location: it.Location, EventType: it.EventType}
	if e.EventType == "" {
		e.EventType = "default"
	}
	if it.WorkingLocationProperties != nil {
		e.WorkingLocation = it.WorkingLocationProperties.Type
	}
	if it.Status == "cancelled" {
		return e, true
	}
	if it.Start == nil || it.End == nil {
		return calendar.Event{}, false
	}
	if it.Start.Date != "" {
		s, err1 := time.Parse(time.DateOnly, it.Start.Date)
		en, err2 := time.Parse(time.DateOnly, it.End.Date)
		if err1 != nil || err2 != nil || !en.After(s) {
			return calendar.Event{}, false
		}
		e.AllDay, e.StartDate, e.EndDate = true, s, en
		return e, true
	}
	s, err1 := time.Parse(time.RFC3339, it.Start.DateTime)
	en, err2 := time.Parse(time.RFC3339, it.End.DateTime)
	if err1 != nil || err2 != nil || en.Before(s) {
		return calendar.Event{}, false
	}
	e.StartAt, e.EndAt = &s, &en
	e.StartDate = calendar.DayOf(s)
	last := en
	if en.After(s) {
		last = en.Add(-time.Nanosecond)
	}
	e.EndDate = calendar.DayOf(last).AddDate(0, 0, 1)
	return e, true
}

func (c *googleClient) CreateCalendar(ctx context.Context, summary, timeZone string) (string, error) {
	res, err := c.svc.Calendars.Insert(&gcal.Calendar{Summary: summary, TimeZone: timeZone,
		Description: "Deadlines and tasks from lifeholder"}).Context(ctx).Do()
	if err != nil {
		return "", mapError(err)
	}
	return res.Id, nil
}

func (c *googleClient) FindEvent(ctx context.Context, calendarID, lhID string) (string, bool, error) {
	res, err := c.svc.Events.List(calendarID).Context(ctx).PrivateExtendedProperty("lhId=" + lhID).ShowDeleted(false).
		MaxResults(1).Fields("items(id)").Do()
	if err != nil {
		return "", false, mapError(err)
	}
	if len(res.Items) == 0 {
		return "", false, nil
	}
	return res.Items[0].Id, true, nil
}

func (c *googleClient) InsertEvent(ctx context.Context, calendarID string, e calendar.NewEvent) (string, error) {
	ev := &gcal.Event{
		Summary: e.Summary, Description: e.Description,
		Start:              &gcal.EventDateTime{Date: e.Start.Format(time.DateOnly)},
		End:                &gcal.EventDateTime{Date: e.End.Format(time.DateOnly)},
		ExtendedProperties: &gcal.EventExtendedProperties{Private: map[string]string{"lhId": e.LHID}},
		Transparency:       "transparent",
	}
	res, err := c.svc.Events.Insert(calendarID, ev).Context(ctx).Do()
	if err != nil {
		return "", mapError(err)
	}
	return res.Id, nil
}

func (c *googleClient) DeleteEvent(ctx context.Context, calendarID, eventID string) error {
	err := c.svc.Events.Delete(calendarID, eventID).Context(ctx).Do()
	var gerr *googleapi.Error
	if errors.As(err, &gerr) && (gerr.Code == http.StatusNotFound || gerr.Code == http.StatusGone) {
		return nil
	}
	if err != nil {
		return mapError(err)
	}
	return nil
}

// mapError turns API and token errors into the package's sentinels.
func mapError(err error) error {
	switch {
	case errors.Is(err, calendar.ErrNeedsReauth):
		return calendar.ErrNeedsReauth
	case errors.Is(err, calendar.ErrNotConnected):
		return calendar.ErrNotConnected
	}
	var rerr *oauth2.RetrieveError
	if errors.As(err, &rerr) && rerr.ErrorCode == "invalid_grant" {
		return calendar.ErrNeedsReauth
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		switch {
		case gerr.Code == http.StatusTooManyRequests || (gerr.Code == http.StatusForbidden && rateLimited(gerr)):
			return &jobs.RateLimitError{Service: "google_calendar", RetryAfter: jobs.ParseRetryAfter(gerr.Header.Get("Retry-After"), time.Now())}
		case gerr.Code == http.StatusUnauthorized:
			return calendar.ErrNeedsReauth
		case gerr.Code == http.StatusForbidden:
			return calendar.ErrNotConnected
		}
		return fmt.Errorf("calendar: api status %d", gerr.Code)
	}
	return fmt.Errorf("calendar: api: %w", err)
}

func rateLimited(gerr *googleapi.Error) bool {
	for _, e := range gerr.Errors {
		if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
			return true
		}
	}
	return false
}
