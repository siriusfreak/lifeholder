package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		env     string
		want    time.Duration
		wantErr bool
	}{
		{"", DefaultPollInterval, false},
		{"30m", 30 * time.Minute, false},
		{"1m", 0, true},
		{"7h", 0, true},
		{"x", 0, true},
	}
	for _, tc := range tests {
		got, err := LoadConfig(func(string) string { return tc.env })
		if (err != nil) != tc.wantErr || got.PollInterval != tc.want {
			t.Errorf("%q: %+v %v", tc.env, got, err)
		}
	}
}

type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type fakeCreator struct{ got []agenttools.Proposal }

func (c *fakeCreator) Propose(_ context.Context, _ scope.Scope, p agenttools.Proposal) (uuid.UUID, error) {
	c.got = append(c.got, p)
	return uuid.New(), nil
}

type fakePlanner struct{ got []agenttools.Proposal }

func (f *fakePlanner) Plan(_ context.Context, _ scope.Scope, p agenttools.Proposal) (agenttools.PlanResult, error) {
	f.got = append(f.got, p)
	return agenttools.PlanResult{ID: uuid.New()}, nil
}

func TestModuleWiring(t *testing.T) {
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	deps := Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Tokens: &fakeTokens{}, Clients: NewClients(),
		Logger: discard}
	m, err := New(Config{}, deps)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tools()) != 2 || m.Tools()[0].Name() != "workday_stats" || m.Tools()[1].Name() != ToolListWorkdays {
		t.Errorf("tools without proposals = %d", len(m.Tools()))
	}
	deps.Proposals = &fakeCreator{}
	deps.Planner = &fakePlanner{}
	if m, err = New(Config{}, deps); err != nil {
		t.Fatal(err)
	}
	var corrections []string
	for _, tl := range m.Tools() {
		if agenttools.IsCorrection(tl) {
			corrections = append(corrections, tl.Name())
		}
	}
	if len(corrections) != 1 || corrections[0] != ToolPlanWorkdays {
		t.Errorf("corrections = %v", corrections)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	reg, err := set.ActionRegistry()
	if err != nil || len(reg.Kinds()) != 2 || !reg.Applicable(ActionWorkdaysSet) || reg.Applicable(ActionCreateEvent) {
		t.Fatalf("actions: %v %v", reg.Kinds(), err)
	}
	tools, err := set.ToolRegistry()
	if err != nil || len(tools.Names()) != 4 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil || len(c.Periodic()) != 3 { // calendar poll, evidence poll (§9.73), upload upkeep
		t.Fatalf("jobs: %v", err)
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/calendar/settings", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no scope: %d", rec.Code)
	}
}

func TestDescribeEvent(t *testing.T) {
	ev, err := CreateEventParams{Title: " Steuererklärung ", Date: "2026-07-31", EndDate: "2026-08-02"}.parse()
	if err != nil {
		t.Fatal(err)
	}
	if got := describeEvent("ru", ev); got != "Добавить «Steuererklärung» на 31.07.2026–02.08.2026 в календарь Lifeholder" {
		t.Errorf("ru = %q", got)
	}
	ev, _ = CreateEventParams{Title: "Deadline", Date: "2026-12-15"}.parse()
	if got := describeEvent("en", ev); got != "Add “Deadline” on 15.12.2026 to the Lifeholder calendar" {
		t.Errorf("en = %q", got)
	}
	for _, p := range []CreateEventParams{{Title: "", Date: "2026-01-01"}, {Title: "x", Date: "2026-02-30"},
		{Title: "x", Date: "2026-01-01", EndDate: "2027-06-01"}} {
		if _, err := p.parse(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", p, err)
		}
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), f.hh.A)))
		})
	}}, NewServer(f.svc), discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do("PUT", "/api/calendar/settings", `{"enabled":true,"office_days":[2,4,7],"commute_km":"11,5"}`)
	var st map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st["commute_km"] != "11.5" {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if days := st["office_days"].([]any); len(days) != 3 || days[0] != 2.0 || days[2] != 7.0 {
		t.Errorf("office days = %v", days)
	}
	if rec := do("PUT", "/api/calendar/settings", `{"enabled":true,"office_days":[8],"commute_km":"1"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad weekday: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/calendar/sync", ""); rec.Code != http.StatusAccepted {
		t.Errorf("sync: %d %s", rec.Code, rec.Body)
	}
	rec = do("PUT", "/api/calendar/days/2026-11-18", `{"kind":"business_trip"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"user"`) {
		t.Fatalf("set day: %d %s", rec.Code, rec.Body)
	}
	rec = do("GET", "/api/calendar/days?month=2026-11", "")
	var days []map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &days) != nil || len(days) != 30 || days[17]["kind"] != "business_trip" {
		t.Fatalf("days: %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/calendar/days?month=2026-13", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("bad month: %d", rec.Code)
	}
	rec = do("GET", "/api/calendar/workdays?year=2026", "")
	var sum map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &sum) != nil || sum["business_trip_days"] != 1.0 ||
		sum["through"] != "2026-11-20" || len(sum["months"].([]any)) != 12 {
		t.Fatalf("workdays: %d %s", rec.Code, rec.Body)
	}
	if rec := do("DELETE", "/api/calendar/days/2026-11-18", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"source":"default"`) {
		t.Errorf("reset: %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/calendar/settings", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "sync_token") {
		t.Errorf("settings: %d %s", rec.Code, rec.Body)
	}
}

func TestWorkers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveSettings(ctx, f.hh.B, SettingsInput{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	ins := &recordingInserter{}
	if _, err := jobstest.Run(t, f.db, NewPollWorker(f.db, ins), PollArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	var mine, spouse int
	for _, j := range ins.syncJobs() {
		switch j.UserID {
		case f.hh.A.UserID:
			mine++
		case f.hh.B.UserID:
			spouse++
		}
	}
	if mine != 1 || spouse != 0 {
		t.Errorf("fan-out: mine=%d spouse=%d", mine, spouse)
	}
	f.cal.add(allDayEvent("e", "Urlaub", "2026-11-23", "2026-11-24"))
	res, err := jobstest.Run(t, f.db, NewSyncWorker(f.svc), SyncArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil)
	if err != nil || res.EventKind != river.EventKindJobCompleted || len(f.storedEvents(t, f.hh.A)) != 1 {
		t.Fatalf("sync job: %+v %v", res, err)
	}
}
