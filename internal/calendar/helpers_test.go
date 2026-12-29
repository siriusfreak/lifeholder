package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// t0 is Friday 20 November 2026, 10:00 Berlin.
var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) syncJobs() []SyncArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []SyncArgs
	for _, a := range r.args {
		if s, ok := a.(SyncArgs); ok {
			out = append(out, s)
		}
	}
	return out
}

type fakeTokens struct{ err error }

func (f *fakeTokens) TokenSource(context.Context, scope.Scope) (oauth2.TokenSource, error) {
	if f.err != nil {
		return nil, f.err
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-token"}), nil
}

// fakeCalendar is an in-memory Calendar (the Client and its factory): a primary calendar whose
// change log hands out sync tokens as log positions, plus app-created calendars that accept inserts
// and deletes. Events are kept in the API's JSON shape and read as the gcalendar plugin reads them;
// the HTTP adapter itself is that plugin's and is tested there.
type fakeCalendar struct {
	t           *testing.T
	mu          sync.Mutex
	log         []map[string]any // primary calendar changes, in order
	expired     map[string]bool
	pageSize    int
	tokensSeen  []string
	calendars   map[string]map[string]map[string]any // calendar id -> event id -> event
	created     int
	inserts     int
	deletes     int
	failInserts bool
}

func newFakeCalendar(t *testing.T) *fakeCalendar {
	return &fakeCalendar{t: t, expired: map[string]bool{}, pageSize: 2, calendars: map[string]map[string]map[string]any{}}
}

func (f *fakeCalendar) add(ev map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, ev)
}

func (f *fakeCalendar) token() string { return "t" + strconv.Itoa(len(f.log)) }

func allDayEvent(id, summary, start, end string) map[string]any {
	return map[string]any{"id": id, "status": "confirmed", "summary": summary, "eventType": "default",
		"start": map[string]any{"date": start}, "end": map[string]any{"date": end}}
}

func cancelled(id string) map[string]any { return map[string]any{"id": id, "status": "cancelled"} }

// Client implements ClientFactory.
func (f *fakeCalendar) Client(_ context.Context, ts oauth2.TokenSource) (Client, error) {
	return &fakeCalendarClient{f: f, ts: ts}, nil
}

type fakeCalendarClient struct {
	f  *fakeCalendar
	ts oauth2.TokenSource
}

var _ Client = (*fakeCalendarClient)(nil)

// errFakeServer is the fake's answer to a request the API would fail.
var errFakeServer = errors.New("calendar: api status 500")

// auth checks the bearer token and locks the fake; the caller unlocks.
func (c *fakeCalendarClient) auth() error {
	tok, err := c.ts.Token()
	if err != nil {
		return err
	}
	if tok.AccessToken != "test-token" {
		return ErrNeedsReauth
	}
	c.f.mu.Lock()
	return nil
}

// Events pages through the change log after the sync token (or from the start), latest version of
// each event only, like the real API.
func (c *fakeCalendarClient) Events(_ context.Context, calendarID, sync, page string) (EventsPage, error) {
	if err := c.auth(); err != nil {
		return EventsPage{}, err
	}
	f := c.f
	defer f.mu.Unlock()
	if calendarID != PrimaryCalendar {
		f.t.Errorf("unexpected events list of %s", calendarID)
	}
	f.tokensSeen = append(f.tokensSeen, sync)
	if f.expired[sync] {
		return EventsPage{}, ErrSyncTokenExpired
	}
	from := 0
	if sync != "" {
		from, _ = strconv.Atoi(strings.TrimPrefix(sync, "t"))
	}
	latest := map[string]int{}
	var order []string
	for i := from; i < len(f.log); i++ {
		id := f.log[i]["id"].(string)
		if _, ok := latest[id]; !ok {
			order = append(order, id)
		}
		latest[id] = i
	}
	var items []map[string]any
	for _, id := range order {
		ev := f.log[latest[id]]
		if sync == "" && ev["status"] == "cancelled" {
			continue
		}
		items = append(items, ev)
	}
	start := 0
	if page != "" {
		start, _ = strconv.Atoi(page)
	}
	end := min(start+f.pageSize, len(items))
	var out EventsPage
	for _, it := range items[start:end] {
		if e, ok := eventOf(it); ok {
			out.Events = append(out.Events, e)
		}
	}
	if end < len(items) {
		out.NextPageToken = strconv.Itoa(end)
	} else {
		out.NextSyncToken = f.token()
	}
	return out, nil
}

// eventOf reads an event in the API's JSON shape as the gcalendar plugin does: all-day events by
// their dates, timed ones by the Berlin days they touch (end exclusive); ok is false for an event
// without usable times (a cancelled event's tombstone keeps only its id and status).
func eventOf(it map[string]any) (Event, bool) {
	str := func(m map[string]any, k string) string { v, _ := m[k].(string); return v }
	e := Event{ID: str(it, "id"), Status: str(it, "status"), Summary: str(it, "summary"), Location: str(it, "location"),
		EventType: str(it, "eventType")}
	if e.EventType == "" {
		e.EventType = "default"
	}
	if wl, ok := it["workingLocationProperties"].(map[string]any); ok {
		e.WorkingLocation = str(wl, "type")
	}
	if e.Status == "cancelled" {
		return e, true
	}
	start, ok1 := it["start"].(map[string]any)
	end, ok2 := it["end"].(map[string]any)
	if !ok1 || !ok2 {
		return Event{}, false
	}
	if d := str(start, "date"); d != "" {
		s, err1 := time.Parse(time.DateOnly, d)
		en, err2 := time.Parse(time.DateOnly, str(end, "date"))
		if err1 != nil || err2 != nil || !en.After(s) {
			return Event{}, false
		}
		e.AllDay, e.StartDate, e.EndDate = true, s, en
		return e, true
	}
	s, err1 := time.Parse(time.RFC3339, str(start, "dateTime"))
	en, err2 := time.Parse(time.RFC3339, str(end, "dateTime"))
	if err1 != nil || err2 != nil || en.Before(s) {
		return Event{}, false
	}
	e.StartAt, e.EndAt = &s, &en
	e.StartDate = DayOf(s)
	last := en
	if en.After(s) {
		last = en.Add(-time.Nanosecond)
	}
	e.EndDate = DayOf(last).AddDate(0, 0, 1)
	return e, true
}

func (c *fakeCalendarClient) CreateCalendar(context.Context, string, string) (string, error) {
	if err := c.auth(); err != nil {
		return "", err
	}
	f := c.f
	defer f.mu.Unlock()
	f.created++
	id := fmt.Sprintf("lh%d@group.calendar.google.com", f.created)
	f.calendars[id] = map[string]map[string]any{}
	return id, nil
}

func (c *fakeCalendarClient) FindEvent(_ context.Context, calendarID, lhID string) (string, bool, error) {
	if err := c.auth(); err != nil {
		return "", false, err
	}
	defer c.f.mu.Unlock()
	for id, ev := range c.f.calendars[calendarID] {
		if ev["extendedProperties"].(map[string]any)["private"].(map[string]any)["lhId"] == lhID {
			return id, true, nil
		}
	}
	return "", false, nil
}

func (c *fakeCalendarClient) InsertEvent(_ context.Context, calendarID string, e NewEvent) (string, error) {
	if err := c.auth(); err != nil {
		return "", err
	}
	f := c.f
	defer f.mu.Unlock()
	if f.failInserts {
		return "", errFakeServer
	}
	f.inserts++
	id := fmt.Sprintf("ev%d", f.inserts)
	f.calendars[calendarID][id] = map[string]any{"summary": e.Summary, "description": e.Description,
		"start": map[string]any{"date": e.Start.Format(time.DateOnly)}, "end": map[string]any{"date": e.End.Format(time.DateOnly)},
		"extendedProperties": map[string]any{"private": map[string]any{"lhId": e.LHID}}, "transparency": "transparent"}
	return id, nil
}

func (c *fakeCalendarClient) DeleteEvent(_ context.Context, calendarID, eventID string) error {
	if err := c.auth(); err != nil {
		return err
	}
	f := c.f
	defer f.mu.Unlock()
	f.deletes++
	delete(f.calendars[calendarID], eventID)
	return nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	tokens *fakeTokens
	cal    *fakeCalendar
	clock  *clock.Fake
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tokens: &fakeTokens{}, cal: newFakeCalendar(t),
		clock: clock.NewFake(t0)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = NewService(d, events.NewOutbox(catalog, f.jobs, f.clock), f.jobs, f.tokens, f.factory(), f.clock, discard)
	if err := f.svc.UseTimeOffSources(kitSource()); err != nil {
		t.Fatal(err)
	}
	return f
}

// kitSource is the time-off source the hibob plugin contributes, over the calendar's kit: HiBob's
// feed (on EvidenceDeps.FeedHosts) and export, stored as hibob.
func kitSource() TimeOffSource {
	return TimeOffSource{Name: "hibob", Source: SourceHiBob, ParseFeed: ParseICS, ParseFile: ParseExport}
}

func (f *fixture) factory() ClientFactory { return f.cal }

func (f *fixture) eventKinds(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events ORDER BY id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) storedEvents(t *testing.T, s scope.Scope) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT event_id, summary FROM calendar_events`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, summary string
			if err := rows.Scan(&id, &summary); err != nil {
				return err
			}
			out[id] = summary
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
