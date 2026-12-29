package share

import (
	"bytes"
	"context"
	"crypto/sha256"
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

func (r *recordingInserter) expireArgs() []ExpireArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ExpireArgs
	for _, a := range r.args {
		if e, ok := a.(ExpireArgs); ok {
			out = append(out, e)
		}
	}
	return out
}

type fakeTasks struct {
	mu    sync.Mutex
	tasks map[string]tasksport.NewTask
	// fail makes the next fail calls return an error (the tasks module being down).
	fail int
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail > 0 {
		f.fail--
		return uuid.Nil, false, errors.New("tasks unavailable")
	}
	k := s.UserID.String() + "|" + t.DedupeKey
	_, existed := f.tasks[k]
	if !existed {
		f.tasks[k] = t
	}
	return uuid.New(), !existed, nil
}

func (f *fakeTasks) byPrefix(s scope.Scope, prefix string) []tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasksport.NewTask
	for k, t := range f.tasks {
		if strings.HasPrefix(k, s.UserID.String()+"|"+prefix) {
			out = append(out, t)
		}
	}
	return out
}

// dbDocs reads the real documents table in the caller's scope, so visibility is RLS's; file contents
// come from a map (the blob store is not part of this module).
type dbDocs struct {
	db    *dbtest.DB
	mu    sync.Mutex
	files map[uuid.UUID][]byte
}

func (d *dbDocs) row(ctx context.Context, tx pgx.Tx, id uuid.UUID) (DocInfo, error) {
	var di DocInfo
	var vis, source string
	err := tx.QueryRow(ctx, `SELECT id, owner_id, visibility, title, filename, mime_type, size_bytes, source
		FROM documents WHERE id = $1`, id).Scan(&di.ID, &di.OwnerID, &vis, &di.Title, &di.Filename, &di.MIMEType, &di.Size, &source)
	if errors.Is(err, pgx.ErrNoRows) {
		return di, ErrNotFound
	}
	di.Shared, di.FromMail = vis == "household", source == "gmail"
	return di, err
}

func (d *dbDocs) Find(ctx context.Context, sc scope.Scope, f DocFilter) ([]DocInfo, error) {
	var out []DocInfo
	err := d.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM documents WHERE title ILIKE '%' || $1 || '%' ORDER BY created_at, id`, f.Query)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, id := range ids {
			di, err := d.row(ctx, tx, id)
			if err != nil {
				return err
			}
			out = append(out, di)
		}
		return nil
	})
	return out, err
}

func (d *dbDocs) Get(ctx context.Context, sc scope.Scope, id uuid.UUID) (DocInfo, error) {
	var di DocInfo
	err := d.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		di, err = d.row(ctx, tx, id)
		return err
	})
	return di, err
}

func (d *dbDocs) Open(ctx context.Context, sc scope.Scope, id uuid.UUID) (io.ReadCloser, error) {
	if _, err := d.Get(ctx, sc, id); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return io.NopCloser(bytes.NewReader(d.files[id])), nil
}

// fakeSummary renders a fixed page per caller.
type fakeSummary struct{}

func (fakeSummary) Kind() string { return SummaryTaxSheet }

func (fakeSummary) Options(_ context.Context, _ scope.Scope, _ string) ([]SummaryOption, error) {
	return []SummaryOption{{Kind: SummaryTaxSheet, Key: "2025", Label: "Tax 2025"}}, nil
}

func (fakeSummary) Render(_ context.Context, sc scope.Scope, key, _ string) (Rendered, error) {
	if key != "2025" {
		return Rendered{}, ErrInvalid
	}
	return Rendered{Title: "Ausfüllhilfe 2025", Filename: "est-2025.html",
		HTML: []byte(`<!doctype html><html><head><title>x</title></head><body class="a"><h1>Sheet of ` + sc.UserID.String() + `</h1></body></html>`)}, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	docs  *dbDocs
	clock *clock.Fake
	svc   *Service
	srv   *httptest.Server
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}},
		docs: &dbDocs{db: d, files: map[uuid.UUID][]byte{}}, clock: clock.NewFake(time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Documents: f.docs,
		Summaries: []Summaries{fakeSummary{}}, Tasks: f.tasks, Stamper: testStamper{}, PublicOrigin: "https://lh.example/", Clock: f.clock,
		Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	mux := http.NewServeMux()
	m.PublicRoutes(mux)
	f.srv = httptest.NewServer(httpx.ClientAddr(httpx.MustTrustedProxies(httpx.DefaultTrustedProxies), nil)(RedactPath(mux)))
	t.Cleanup(f.srv.Close)
	return f
}

// addDoc inserts a document owned by sc with the given visibility and source, and its file.
func (f *fixture) addDoc(t *testing.T, sc scope.Scope, vis scope.Visibility, source, title, mimeType string, data []byte) uuid.UUID {
	t.Helper()
	sum := sha256.Sum256(append([]byte(title), data...))
	var id uuid.UUID
	err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
				mime_type, size_bytes, filename, title, source)
			VALUES ($1, $2, $3, gen_random_uuid(), $4, $5, $6, $7 || '.bin', $7, $8) RETURNING id`,
			sc.UserID, sc.HouseholdID, string(vis), sum[:], mimeType, len(data), title, source).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.docs.mu.Lock()
	f.docs.files[id] = data
	f.docs.mu.Unlock()
	return id
}

func (f *fixture) setVisibility(t *testing.T, sc scope.Scope, id uuid.UUID, vis scope.Visibility) {
	t.Helper()
	err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `UPDATE documents SET visibility = $2 WHERE id = $1`, id, string(vis))
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// client does not follow redirects and keeps cookies per test.
func (f *fixture) client() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func tokenOfURL(t *testing.T, u string) string {
	t.Helper()
	i := strings.Index(u, PublicPrefix)
	if i < 0 {
		t.Fatalf("no share path in %q", u)
	}
	return u[i+len(PublicPrefix):]
}

func readAll(t *testing.T, r *http.Response) string {
	t.Helper()
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func (f *fixture) get(t *testing.T, c *http.Client, path string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, f.srv.URL+path, nil)
	req.Header.Set("X-Forwarded-For", "203.0.113.77")
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (f *fixture) post(t *testing.T, c *http.Client, path, form string, cookies ...*http.Cookie) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+path, strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Forwarded-For", "10.0.0.1, 2001:db8:abcd:12::1")
	for _, ck := range cookies {
		req.AddCookie(ck)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}
