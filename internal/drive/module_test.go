package drive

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
		{"5m", 5 * time.Minute, false},
		{"10s", 0, true},
		{"2h", 0, true},
		{"soon", 0, true},
	}
	for _, tc := range tests {
		got, err := LoadConfig(func(k string) string {
			if k == "DRIVE_POLL_INTERVAL" {
				return tc.env
			}
			return ""
		})
		if (err != nil) != tc.wantErr || got.PollInterval != tc.want || (err == nil && got.DefaultFolder != DefaultFolderName) {
			t.Errorf("%q: %+v %v", tc.env, got, err)
		}
	}
	for env, want := range map[string]string{" Scans ": "Scans", "From_BrotherDevice": DefaultFolderName, "a\nb": ""} {
		got, err := LoadConfig(func(k string) string {
			if k == "DRIVE_DEFAULT_FOLDER" {
				return env
			}
			return ""
		})
		if (want == "") != (err != nil) || got.DefaultFolder != want {
			t.Errorf("DRIVE_DEFAULT_FOLDER=%q: %+v %v", env, got, err)
		}
	}
}

// A configured default folder is the one a watch starts with; without one it is DefaultFolderName.
func TestDefaultFolderFromConfig(t *testing.T) {
	m, err := New(Config{DefaultFolder: "Scans"}, Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{},
		Tokens: &fakeTokens{}, Sink: &dbSink{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Service().defaultFolder; got != "Scans" {
		t.Fatalf("default folder = %q", got)
	}
	svc := NewService(nopDB{}, nopPublisher{}, &recordingInserter{}, &fakeTokens{}, &folders{}, &dbSink{}, nil, nil)
	if svc.defaultFolder != DefaultFolderName {
		t.Fatalf("NewService default folder = %q", svc.defaultFolder)
	}
}

type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

func TestModuleWiring(t *testing.T) {
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Config{}, Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Tokens: &fakeTokens{},
		Sink: &dbSink{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 1 {
		t.Errorf("periodic = %d", len(c.Periodic()))
	}
	// Routes sit behind the chain: without a scope the API answers 401.
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/drive/settings", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no scope: %d", rec.Code)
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
	if rec := do("POST", "/api/drive/sync", ""); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "drive_not_configured") {
		t.Fatalf("sync before save: %d %s", rec.Code, rec.Body)
	}
	rec := do("PUT", "/api/drive/settings", `{"enabled":true,"folder_name":"From_BrotherDevice","default_visibility":"household"}`)
	var st map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &st) != nil || st["default_visibility"] != "household" ||
		st["connection"] != "connected" || st["configured"] != true {
		t.Fatalf("save: %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/drive/settings", `{"enabled":true,"folder_name":"x","default_visibility":"public"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad visibility: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/drive/sync", ""); rec.Code != http.StatusAccepted {
		t.Errorf("sync: %d %s", rec.Code, rec.Body)
	}
	f.drive.put("scan", "scan.pdf", "application/pdf", pdfBytes("s"), t0)
	if _, err := f.svc.Sync(context.Background(), f.hh.A); err != nil {
		t.Fatal(err)
	}
	rec = do("GET", "/api/drive/imports?limit=5", "")
	var imports []map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &imports) != nil || len(imports) != 1 || imports[0]["status"] != "imported" ||
		imports[0]["document_id"] == nil {
		t.Fatalf("imports: %d %s", rec.Code, rec.Body)
	}
	// Sealed or internal state never leaves: no page token in the settings response.
	rec = do("GET", "/api/drive/settings", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "page_token") || !strings.Contains(rec.Body.String(), `"imported_count":1`) {
		t.Fatalf("settings: %d %s", rec.Code, rec.Body)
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
	// Only enabled watches are synced; other households' tests may add their own, so look for ours.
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

	f.drive.put("scan", "scan.pdf", "application/pdf", pdfBytes("s"), t0)
	res, err := jobstest.Run(t, f.db, NewSyncWorker(f.svc), SyncArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil)
	if err != nil || res.EventKind != river.EventKindJobCompleted || f.drive.downloadCount("scan") != 1 {
		t.Fatalf("sync job: %+v %v", res, err)
	}
	stranger := scope.Scope{UserID: uuid.New(), HouseholdID: f.hh.ID}
	if res, err := jobstest.Run(t, f.db, NewSyncWorker(f.svc), SyncArgs{ScopedArgs: jobs.Scoped(stranger)}, nil); err != nil ||
		res.EventKind != river.EventKindJobCancelled {
		t.Fatalf("unconfigured job: %+v %v", res, err)
	}
}
