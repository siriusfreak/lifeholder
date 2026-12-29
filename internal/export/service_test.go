package export

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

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

func (r *recordingInserter) of(kind string) []river.JobArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []river.JobArgs
	for _, a := range r.args {
		if a.Kind() == kind {
			out = append(out, a)
		}
	}
	return out
}

type fakeTasks struct {
	mu     sync.Mutex
	open   map[string]tasksport.NewTask
	closed map[string]bool
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	_, had := f.open[k]
	f.open[k] = t
	return uuid.New(), !had, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	if _, ok := f.open[k]; !ok || f.closed[k] {
		return false, nil
	}
	f.closed[k] = true
	return true, nil
}

func (f *fakeTasks) state(s scope.Scope, id uuid.UUID) (open, closed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + todoKey(id)
	_, open = f.open[k]
	return open, f.closed[k]
}

// scopedSource is fakeSource for the real household's members (ids differ per test database).
type scopedSource struct{ a, b uuid.UUID }

func (scopedSource) Name() string { return "test" }

func (s scopedSource) Export(_ context.Context, sc scope.Scope, _ Query, out Sink) error {
	rows, err := out.Table(TableSpec{Name: "test/rows", Columns: []Column{{Key: "text", Type: TypeText}}})
	if err != nil {
		return err
	}
	other := s.b
	if sc.UserID == s.b {
		other = s.a
	}
	for _, r := range []Row{{OwnerID: sc.UserID, Values: []any{"mine"}}, {OwnerID: other, Shared: true, Values: []any{"ours"}},
		{OwnerID: other, Values: []any{"theirs private"}}} {
		if err := rows.Add(r); err != nil {
			return err
		}
	}
	mail, err := out.Table(TableSpec{Name: "mail/emails", Mail: true, Columns: []Column{{Key: "subject", Type: TypeText}}})
	if err != nil {
		return err
	}
	return mail.Add(Row{OwnerID: sc.UserID, Values: []any{"my mail"}})
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	blobs *blob.Memory
	clock *clock.Fake
	svc   *Service
	mod   *Module
}

type fakeOptions struct{}

func (fakeOptions) TaxYears(context.Context, scope.Scope) ([]int, error) {
	return []int{2025, 2024}, nil
}
func (fakeOptions) HasMail(context.Context, scope.Scope) (bool, error) { return true, nil }

func newFixture(t *testing.T, start time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{open: map[string]tasksport.NewTask{}, closed: map[string]bool{}},
		blobs: blob.NewMemory(nil), clock: clock.NewFake(start)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	docs := testDocs()
	for i := range docs.docs {
		// Re-own the fixture documents to this household's members.
		if docs.docs[i].OwnerID == me {
			docs.docs[i].OwnerID = f.hh.A.UserID
		} else {
			docs.docs[i].OwnerID = f.hh.B.UserID
		}
	}
	f.mod, err = New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Blobs: f.blobs,
		Sources: []Source{scopedSource{a: f.hh.A.UserID, b: f.hh.B.UserID}}, Documents: docs,
		Summaries: []Summaries{fakeSummaries{}}, Options: fakeOptions{}, Tasks: f.tasks, Clock: f.clock,
		Location: time.UTC, Logger: discard, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = f.mod.Service()
	return f
}

func (f *fixture) objects() int {
	return f.blobs.Len()
}

func (f *fixture) readZip(t *testing.T, sc scope.Scope, id uuid.UUID) Archive {
	t.Helper()
	d, err := f.svc.Download(context.Background(), sc, id)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Body.Close()
	data, err := io.ReadAll(d.Body)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(data)) != d.Size {
		t.Fatalf("size %d, header says %d", len(data), d.Size)
	}
	a, err := ReadArchive(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRunsIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO export_runs (owner_id, household_id, visibility, preset) VALUES ($1, $2, $3, 'full')
			RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM export_runs WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	}, dbtest.PrivateOnly())
}

func TestCreateBuildDownloadExpire(t *testing.T) {
	f := newFixture(t, time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	run, err := f.svc.Create(ctx, a, Input{Preset: PresetFull, Lang: "de", IncludeHousehold: true, IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != StatusQueued || len(f.jobs.of("export.build")) != 1 {
		t.Fatalf("queued: %+v", run)
	}
	if _, err := f.svc.Download(ctx, a, run.ID); !errors.Is(err, ErrNotReady) {
		t.Fatalf("download before the build: %v", err)
	}
	if err := f.svc.Build(ctx, a, run.ID); err != nil {
		t.Fatal(err)
	}
	o, err := f.svc.Overview(ctx, a)
	if err != nil || len(o.Runs) != 1 {
		t.Fatalf("overview: %v %+v", err, o)
	}
	got := o.Runs[0]
	if got.Status != StatusDone || got.SizeBytes == 0 || got.TableCount != 2 || got.FileCount != 3 ||
		got.ExpiresAt == nil || !got.ExpiresAt.Equal(f.clock.Now().Add(7*24*time.Hour)) {
		t.Fatalf("done run: %+v", got)
	}
	if open, _ := f.tasks.state(a, run.ID); !open {
		t.Fatal("no ready to-do")
	}
	arch := f.readZip(t, a, run.ID)
	rows := arch.Tables["test/rows"]
	if len(rows) != 2 || rows[0]["text"] != "mine" || rows[1]["text"] != "ours" {
		t.Fatalf("rows: %v", rows)
	}
	if _, ok := arch.Tables["mail/emails"]; ok {
		t.Fatal("mail without the tick")
	}
	if arch.Manifest.Person != "A" || arch.Manifest.Partner != "B" {
		t.Fatalf("names: %+v", arch.Manifest)
	}
	if _, closed := f.tasks.state(a, run.ID); !closed {
		t.Fatal("the download did not close the to-do")
	}
	// The spouse never sees the run.
	if _, err := f.svc.Download(ctx, b, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse download: %v", err)
	}
	if ob, _ := f.svc.Overview(ctx, b); len(ob.Runs) != 0 {
		t.Fatalf("spouse overview: %+v", ob.Runs)
	}
	if err := f.svc.Delete(ctx, b, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse delete: %v", err)
	}
	o, _ = f.svc.Overview(ctx, a)
	if o.Runs[0].Downloads != 1 || o.Runs[0].LastDownloadAt == nil {
		t.Fatalf("download counter: %+v", o.Runs[0])
	}

	// Expiry: refused from the second on, removed by the job.
	f.clock.Advance(7*24*time.Hour + time.Second)
	if _, err := f.svc.Download(ctx, a, run.ID); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired download: %v", err)
	}
	if f.objects() == 0 {
		t.Fatal("parts gone before the job")
	}
	// The fan-out (real clock: the fake one is in the past) picks the member up.
	if err := (&PeriodicWorker{db: f.db, ins: f.jobs}).Work(ctx, &river.Job[PeriodicArgs]{}); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs.of("export.expire")) != 1 {
		t.Fatalf("fan-out: %v", f.jobs.of("export.expire"))
	}
	res, err := f.svc.Expire(ctx, a)
	if err != nil || res.Expired != 1 {
		t.Fatalf("expire: %+v %v", res, err)
	}
	if f.objects() != 0 {
		t.Fatalf("parts left: %d", f.objects())
	}
	o, _ = f.svc.Overview(ctx, a)
	if o.Runs[0].Status != StatusExpired {
		t.Fatalf("status: %s", o.Runs[0].Status)
	}
	// 30 days later the ended run is purged.
	f.clock.Advance(31 * 24 * time.Hour)
	if res, err := f.svc.Expire(ctx, a); err != nil || res.Purged != 1 {
		t.Fatalf("purge: %+v %v", res, err)
	}
	if o, _ = f.svc.Overview(ctx, a); len(o.Runs) != 0 {
		t.Fatalf("purged run listed: %+v", o.Runs)
	}
}

func TestCreateRulesAndMail(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC))
	ctx := context.Background()
	a := f.hh.A
	y := 2025
	future := 2030
	for i, in := range []Input{
		{Preset: PresetFull, Lang: "de", TaxYear: &y},
		{Preset: PresetTaxAdvisor, Lang: "de"},
		{Preset: PresetTaxAdvisor, Lang: "de", TaxYear: &future},
		{Preset: "everything", Lang: "de"},
		{Preset: PresetFull, Lang: "fr"},
	} {
		if _, err := f.svc.Create(ctx, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d: %v", i, err)
		}
	}
	if _, err := f.svc.Create(ctx, a, Input{Preset: PresetFull, Lang: "de", IncludeMail: true}); !errors.Is(err, ErrMailConfirm) {
		t.Fatalf("mail without confirmation: %v", err)
	}
	run, err := f.svc.Create(ctx, a, Input{Preset: PresetTaxAdvisor, TaxYear: &y, Lang: "ru", IncludeMail: true, ConfirmMail: true,
		IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, a, Input{Preset: PresetFull, Lang: "de"}); !errors.Is(err, ErrRunning) {
		t.Fatalf("second at once: %v", err)
	}
	// The spouse may make their own at the same time.
	runB, err := f.svc.Create(ctx, f.hh.B, Input{Preset: PresetFull, Lang: "en", IncludeFiles: true, IncludeMail: true, ConfirmMail: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Build(ctx, a, run.ID); err != nil {
		t.Fatal(err)
	}
	arch := f.readZip(t, a, run.ID)
	if mail := arch.Tables["mail/emails"]; len(mail) != 1 || mail[0]["subject"] != "my mail" {
		t.Fatalf("mail: %v", mail)
	}
	if arch.Manifest.Preset != PresetTaxAdvisor || *arch.Manifest.TaxYear != 2025 {
		t.Fatalf("preset: %+v", arch.Manifest)
	}
	// B's archive: own mail document only, never A's (A owns the mail documents of the fixture).
	if err := f.svc.Build(ctx, f.hh.B, runB.ID); err != nil {
		t.Fatal(err)
	}
	archB := f.readZip(t, f.hh.B, runB.ID)
	for _, r := range archB.Tables["documents/index"] {
		if r["title"] == "Amazon Rechnung" {
			t.Fatal("A's mail document in B's archive")
		}
		if r["owner"] != "me" && r["shared"] != true {
			t.Fatalf("A's private document: %v", r)
		}
	}
	if len(archB.Tables["test/rows"]) != 1 {
		t.Fatalf("B without household: %v", archB.Tables["test/rows"])
	}
	// A run being built cannot be deleted; a finished one can, with its parts.
	before := f.objects()
	if err := f.svc.Delete(ctx, a, run.ID); err != nil {
		t.Fatal(err)
	}
	if f.objects() >= before {
		t.Fatal("parts not deleted")
	}
	r3, err := f.svc.Create(ctx, a, Input{Preset: PresetFull, Lang: "de"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE export_runs SET status = 'running', started_at = $2 WHERE id = $1`, r3.ID, f.clock.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, a, r3.ID); !errors.Is(err, ErrRunning) {
		t.Fatalf("delete while running: %v", err)
	}
	// A run whose job was lost is failed after an hour; a retry of the build then leaves it alone.
	f.clock.Advance(2 * time.Hour)
	if res, err := f.svc.Expire(ctx, a); err != nil || res.Stale != 1 {
		t.Fatalf("stale: %+v %v", res, err)
	}
	if err := f.svc.Build(ctx, a, r3.ID); err != nil {
		t.Fatal(err)
	}
	o, _ := f.svc.Overview(ctx, a)
	if o.Runs[0].Status != StatusFailed || o.Runs[0].ErrorClass != "interrupted" {
		t.Fatalf("stale run: %+v", o.Runs[0])
	}
	if !o.HasMail || len(o.TaxYears) != 2 {
		t.Fatalf("options: %+v", o)
	}
	// A deleted queued run's job finds nothing to do.
	r4, err := f.svc.Create(ctx, a, Input{Preset: PresetFull, Lang: "de"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Delete(ctx, a, r4.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Build(ctx, a, r4.ID); err != nil {
		t.Fatalf("build of a deleted run: %v", err)
	}
}

// failingBlobs fails the second Put: the run ends failed with a content-free class, without parts.
type failingBlobs struct {
	*blob.Memory
	mu   sync.Mutex
	puts int
}

func (f *failingBlobs) Put(ctx context.Context, r io.Reader, ct string) (blob.Object, error) {
	f.mu.Lock()
	f.puts++
	n := f.puts
	f.mu.Unlock()
	if n == 1 {
		return blob.Object{}, errors.New("blob: put: connection refused to minio.local with secret details")
	}
	return f.Memory.Put(ctx, r, ct)
}

func TestBuildFailureIsRecordedWithoutContent(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC))
	ctx := context.Background()
	fb := &failingBlobs{Memory: blob.NewMemory(nil)}
	f.svc.blobs = fb
	run, err := f.svc.Create(ctx, f.hh.A, Input{Preset: PresetFull, Lang: "de", IncludeFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Build(ctx, f.hh.A, run.ID); err != nil {
		t.Fatal(err)
	}
	o, _ := f.svc.Overview(ctx, f.hh.A)
	if o.Runs[0].Status != StatusFailed || o.Runs[0].ErrorClass != "storage" {
		t.Fatalf("failed run: %+v", o.Runs[0])
	}
	if n := fb.Len(); n != 0 {
		t.Fatalf("parts left: %d", n)
	}
	// A new run is possible again.
	if _, err := f.svc.Create(ctx, f.hh.A, Input{Preset: PresetFull, Lang: "de"}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPRoundTrip(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC))
	who := map[string]scope.Scope{"a": f.hh.A, "b": f.hh.B}
	auth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sc, ok := who[r.Header.Get("X-Test-User")]
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), sc)))
		})
	}
	mux := http.NewServeMux()
	f.mod.Routes(mux, httpx.Chain{auth})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	do := func(user, method, path, body string) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-Test-User", user)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res, b
	}
	res, body := do("a", "POST", "/api/export/runs", `{"preset":"full","lang":"de","include_mail":true}`)
	if res.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(string(body), "mail_confirm_required") {
		t.Fatalf("mail without confirmation: %d %s", res.StatusCode, body)
	}
	res, body = do("a", "POST", "/api/export/runs", `{"preset":"tax_advisor","tax_year":2025,"lang":"de"}`)
	if res.StatusCode != http.StatusAccepted {
		t.Fatalf("create: %d %s", res.StatusCode, body)
	}
	var run struct {
		ID               uuid.UUID `json:"id"`
		Status           string    `json:"status"`
		IncludeHousehold bool      `json:"include_household"`
	}
	_ = json.Unmarshal(body, &run)
	if run.Status != "queued" || !run.IncludeHousehold {
		t.Fatalf("run: %s", body)
	}
	if res, body = do("a", "POST", "/api/export/runs", `{"preset":"full","lang":"de"}`); res.StatusCode != http.StatusConflict ||
		!strings.Contains(string(body), "already_running") {
		t.Fatalf("second: %d %s", res.StatusCode, body)
	}
	if res, _ = do("a", "GET", "/api/export/runs/"+run.ID.String()+"/download", ""); res.StatusCode != http.StatusConflict {
		t.Fatalf("not ready: %d", res.StatusCode)
	}
	if err := f.svc.Build(context.Background(), f.hh.A, run.ID); err != nil {
		t.Fatal(err)
	}
	res, body = do("a", "GET", "/api/export/runs/"+run.ID.String()+"/download", "")
	if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "application/zip" ||
		!strings.Contains(res.Header.Get("Content-Disposition"), "lifeholder-steuer-2025-2026-11-22.zip") ||
		res.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
	if _, err := ReadArchive(bytes.NewReader(body), int64(len(body))); err != nil {
		t.Fatal(err)
	}
	if res, _ = do("b", "GET", "/api/export/runs/"+run.ID.String()+"/download", ""); res.StatusCode != http.StatusNotFound {
		t.Fatalf("spouse: %d", res.StatusCode)
	}
	res, body = do("a", "GET", "/api/export", "")
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"schema_version":1`) ||
		!strings.Contains(string(body), `"tax_years":[2025,2024]`) || strings.Contains(string(body), "part") {
		t.Fatalf("overview: %d %s", res.StatusCode, body)
	}
	if res, _ = do("", "GET", "/api/export", ""); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no scope: %d", res.StatusCode)
	}
	if res, _ = do("a", "DELETE", "/api/export/runs/"+run.ID.String(), ""); res.StatusCode != http.StatusNoContent {
		t.Fatalf("delete: %d", res.StatusCode)
	}
}
