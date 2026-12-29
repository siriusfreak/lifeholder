package gcalendar

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"
	gcal "google.golang.org/api/calendar/v3"
	"google.golang.org/api/googleapi"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	calendar "github.com/siriusfreak/lifeholder/sdk/ports/calendar"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func apiTimed(id, start, end string) *gcal.Event {
	return &gcal.Event{Id: id, Status: "confirmed", Summary: "x", Start: &gcal.EventDateTime{DateTime: start},
		End: &gcal.EventDateTime{DateTime: end}}
}

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestToEventDates(t *testing.T) {
	// A late-evening event ending after midnight Berlin time covers two Berlin days.
	ev, ok := toEvent(apiTimed("e1", "2026-11-20T22:00:00+01:00", "2026-11-21T01:00:00+01:00"))
	if !ok || !ev.StartDate.Equal(day(2026, 11, 20)) || !ev.EndDate.Equal(day(2026, 11, 22)) || ev.AllDay {
		t.Fatalf("timed = %+v %v", ev, ok)
	}
	// UTC evening is already the next Berlin day.
	ev, ok = toEvent(apiTimed("e2", "2026-11-20T23:30:00Z", "2026-11-21T00:30:00Z"))
	if !ok || !ev.StartDate.Equal(day(2026, 11, 21)) || !ev.EndDate.Equal(day(2026, 11, 22)) {
		t.Fatalf("utc = %+v %v", ev, ok)
	}
	if _, ok := toEvent(apiTimed("e3", "garbage", "2026-11-21T00:30:00Z")); ok {
		t.Error("garbage time accepted")
	}
	ev, ok = toEvent(&gcal.Event{Id: "e4", Status: "confirmed", EventType: "workingLocation",
		WorkingLocationProperties: &gcal.EventWorkingLocationProperties{Type: "homeOffice"},
		Start: &gcal.EventDateTime{Date: "2026-11-23"}, End: &gcal.EventDateTime{Date: "2026-11-24"}})
	if !ok || !ev.AllDay || ev.WorkingLocation != "homeOffice" || !ev.StartDate.Equal(day(2026, 11, 23)) {
		t.Fatalf("all day = %+v %v", ev, ok)
	}
	if ev, ok := toEvent(&gcal.Event{Id: "e5", Status: "cancelled"}); !ok || ev.Status != "cancelled" || ev.EventType != "default" {
		t.Fatalf("tombstone = %+v %v", ev, ok)
	}
}

// fakeCalendar is an httptest Calendar v3 for the client's requests.
type fakeCalendar struct {
	mu       sync.Mutex
	requests []string
	inserted map[string]any
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeCalendar) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	q := r.URL.Query()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/calendars/primary/events" && q.Get("syncToken") == "old":
		writeJSON(w, http.StatusGone, map[string]any{"error": map[string]any{"code": 410, "message": "Gone"}})
	case r.Method == http.MethodGet && r.URL.Path == "/calendars/primary/events":
		writeJSON(w, http.StatusOK, map[string]any{"nextSyncToken": "t1", "items": []any{
			map[string]any{"id": "a", "status": "confirmed", "summary": "Urlaub", "start": map[string]any{"date": "2026-11-23"},
				"end": map[string]any{"date": "2026-11-25"}},
			map[string]any{"id": "b", "status": "confirmed", "start": map[string]any{"dateTime": "bad"}, "end": map[string]any{"dateTime": "bad"}},
		}})
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/events"):
		if q.Get("privateExtendedProperty") == "lhId=p1" && f.inserted != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []any{map[string]any{"id": "ev1"}}})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	case r.Method == http.MethodPost && r.URL.Path == "/calendars":
		writeJSON(w, http.StatusOK, map[string]any{"id": "lh1@group.calendar.google.com"})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/events"):
		_ = json.NewDecoder(r.Body).Decode(&f.inserted)
		writeJSON(w, http.StatusOK, map[string]any{"id": "ev1"})
	case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/events/gone"):
		writeJSON(w, http.StatusGone, map[string]any{"error": map[string]any{"code": 410, "message": "Gone"}})
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "nope"}})
	}
}

func TestClient(t *testing.T) {
	fake := &fakeCalendar{}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ctx := context.Background()
	c, err := Factory{HTTPClient: srv.Client(), BaseURL: srv.URL}.Client(ctx, oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "tok"}))
	if err != nil {
		t.Fatal(err)
	}
	page, err := c.Events(ctx, "primary", "", "")
	if err != nil || page.NextSyncToken != "t1" || len(page.Events) != 1 || page.Events[0].Summary != "Urlaub" ||
		!page.Events[0].EndDate.Equal(day(2026, 11, 25)) {
		t.Fatalf("events %+v %v", page, err)
	}
	if _, err := c.Events(ctx, "primary", "old", ""); !errors.Is(err, calendar.ErrSyncTokenExpired) {
		t.Fatalf("expired sync token: %v", err)
	}
	id, err := c.CreateCalendar(ctx, "Lifeholder", "Europe/Berlin")
	if err != nil || id == "" {
		t.Fatalf("create %q %v", id, err)
	}
	if _, found, err := c.FindEvent(ctx, id, "p1"); err != nil || found {
		t.Fatalf("find before insert: %v %v", found, err)
	}
	ev, err := c.InsertEvent(ctx, id, calendar.NewEvent{LHID: "p1", Summary: "Frist", Start: day(2026, 12, 15), End: day(2026, 12, 16)})
	if err != nil || ev != "ev1" {
		t.Fatalf("insert %q %v", ev, err)
	}
	start, _ := fake.inserted["start"].(map[string]any)
	props, _ := fake.inserted["extendedProperties"].(map[string]any)
	if start["date"] != "2026-12-15" || props["private"].(map[string]any)["lhId"] != "p1" || fake.inserted["transparency"] != "transparent" {
		t.Fatalf("inserted %v", fake.inserted)
	}
	if got, found, err := c.FindEvent(ctx, id, "p1"); err != nil || !found || got != "ev1" {
		t.Fatalf("find after insert: %q %v %v", got, found, err)
	}
	if err := c.DeleteEvent(ctx, id, "ev1"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteEvent(ctx, id, "gone"); err != nil {
		t.Fatalf("delete of a gone event: %v", err)
	}
}

func TestMapError(t *testing.T) {
	for name, tc := range map[string]struct {
		in   error
		want error
	}{
		"401":           {&googleapi.Error{Code: 401}, calendar.ErrNeedsReauth},
		"403":           {&googleapi.Error{Code: 403}, calendar.ErrNotConnected},
		"invalid_grant": {&oauth2.RetrieveError{ErrorCode: "invalid_grant"}, calendar.ErrNeedsReauth},
	} {
		if got := mapError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("%s: %v", name, got)
		}
	}
	var rl *jobs.RateLimitError
	if !errors.As(mapError(&googleapi.Error{Code: 429}), &rl) {
		t.Error("429 is not a rate limit")
	}
	if err := mapError(&googleapi.Error{Code: 500, Message: "summary: secret"}); strings.Contains(err.Error(), "secret") {
		t.Errorf("api error text leaks: %v", err)
	}
}

// api answers every request with an empty page and records where it went.
type api struct {
	mu    sync.Mutex
	calls []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r.URL.Host+r.URL.Path)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"nextSyncToken":"t9","items":[]}`)), Request: r}, nil
}

// TestPlugin: the plugin contributes the calendar API, which reaches Google through the host's
// client on Google's API host only.
func TestPlugin(t *testing.T) {
	a := &api{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: a})
	var ls []calendar.EventsLink
	for _, c := range host.Contributions[calendar.EventsLink](b.Graph) {
		ls = append(ls, c.Value)
	}
	if len(ls) != 1 || ls[0].Provider != "gcalendar" || ls[0].Clients == nil {
		t.Fatalf("contributions = %+v", ls)
	}
	c, err := ls[0].Clients.Client(context.Background(), oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "at"}))
	if err != nil {
		t.Fatal(err)
	}
	if p, err := c.Events(context.Background(), "primary", "", ""); err != nil || p.NextSyncToken != "t9" {
		t.Fatalf("events %+v %v", p, err)
	}
	if len(a.calls) != 1 || a.calls[0] != "www.googleapis.com/calendar/v3/calendars/primary/events" {
		t.Fatalf("calls = %v", a.calls)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}
