package drive

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// recordingInserter stands in for River.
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

// fakeTokens answers TokenSource with err, or a static token.
type fakeTokens struct{ err error }

func (f *fakeTokens) TokenSource(context.Context, scope.Scope) (oauth2.TokenSource, error) {
	if f.err != nil {
		return nil, f.err
	}
	return oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-token"}), nil
}

// dbSink stands in for documents.Service.Upload: it inserts a real documents row (the FK target)
// in the caller's scope, deduplicated by content like the real one.
type dbSink struct {
	db      *dbtest.DB
	mu      sync.Mutex
	uploads []ImportedFile
	err     error
}

func (s *dbSink) Upload(ctx context.Context, sc scope.Scope, f ImportedFile) (uuid.UUID, bool, error) {
	s.mu.Lock()
	s.uploads = append(s.uploads, f)
	err := s.err
	s.mu.Unlock()
	if err != nil {
		return uuid.Nil, false, err
	}
	sum := sha256.Sum256(f.Data)
	var id uuid.UUID
	created := false
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
				size_bytes, filename, title, source, source_ref)
			VALUES ($1, $2, $3, gen_random_uuid(), $4, 'application/pdf', $5, $6, $6, 'drive', $7)
			ON CONFLICT (owner_id, sha256) DO NOTHING RETURNING id`,
			sc.UserID, sc.HouseholdID, string(f.Visibility), sum[:], len(f.Data), f.Filename, f.SourceRef).Scan(&id)
		if err == nil {
			created = true
			return nil
		}
		if err != pgx.ErrNoRows {
			return err
		}
		return tx.QueryRow(ctx, `SELECT id FROM documents WHERE owner_id = $1 AND sha256 = $2`, sc.UserID, sum[:]).Scan(&id)
	})
	return id, created, err
}

func (s *dbSink) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.uploads)
}

// fakeDrive is an in-memory Drive (the Client and its factory): one folder, a list of files and a
// changes log whose page tokens are positions in the log. Every call must carry the bearer token.
// The HTTP adapter is the gdrive plugin's and is tested there.
type fakeDrive struct {
	t          *testing.T
	mu         sync.Mutex
	folderName string
	folderID   string
	files      map[string]driveFile
	log        []string // file ids in change order
	downloads  map[string]int
	tokensSeen []string
	pageSize   int
	staleToken string
	listCalls  int
}

type driveFile struct {
	File
	content []byte
}

func newFakeDrive(t *testing.T) *fakeDrive {
	return &fakeDrive{t: t, folderName: DefaultFolderName, folderID: "folder1", files: map[string]driveFile{},
		downloads: map[string]int{}, pageSize: 2}
}

func (f *fakeDrive) put(id, name, mime string, content []byte, modified time.Time, parents ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(parents) == 0 {
		parents = []string{f.folderID}
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(content))[:32]
	f.files[id] = driveFile{File: File{ID: id, Name: name, MIMEType: mime, MD5: sum, Size: int64(len(content)),
		ModifiedTime: modified.UTC().Truncate(time.Second), Parents: parents}, content: content}
	f.log = append(f.log, id)
}

func (f *fakeDrive) startToken() string { return strconv.Itoa(len(f.log) + 1) }

// Client implements ClientFactory.
func (f *fakeDrive) Client(_ context.Context, ts oauth2.TokenSource) (Client, error) {
	return &fakeDriveClient{f: f, ts: ts}, nil
}

type fakeDriveClient struct {
	f  *fakeDrive
	ts oauth2.TokenSource
}

var _ Client = (*fakeDriveClient)(nil)

// auth checks the bearer token and locks the fake; the caller unlocks.
func (c *fakeDriveClient) auth() error {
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

func (c *fakeDriveClient) FindFolder(_ context.Context, name string) (string, error) {
	if err := c.auth(); err != nil {
		return "", err
	}
	defer c.f.mu.Unlock()
	if name != c.f.folderName {
		return "", ErrFolderNotFound
	}
	return c.f.folderID, nil
}

func (c *fakeDriveClient) StartPageToken(context.Context) (string, error) {
	if err := c.auth(); err != nil {
		return "", err
	}
	defer c.f.mu.Unlock()
	return c.f.startToken(), nil
}

func (c *fakeDriveClient) Changes(_ context.Context, token string) ([]File, string, string, error) {
	if err := c.auth(); err != nil {
		return nil, "", "", err
	}
	f := c.f
	defer f.mu.Unlock()
	f.tokensSeen = append(f.tokensSeen, token)
	pos, err := strconv.Atoi(token)
	if err != nil || token == f.staleToken || pos < 1 || pos > len(f.log)+1 {
		return nil, "", "", ErrInvalidPageToken
	}
	end := min(pos-1+f.pageSize, len(f.log))
	var out []File
	for _, id := range f.log[pos-1 : end] {
		out = append(out, f.files[id].File)
	}
	if end < len(f.log) {
		return out, strconv.Itoa(end + 1), "", nil
	}
	return out, "", f.startToken(), nil
}

func (c *fakeDriveClient) ListFolder(_ context.Context, folderID string, since time.Time, _ string) ([]File, string, error) {
	if err := c.auth(); err != nil {
		return nil, "", err
	}
	f := c.f
	defer f.mu.Unlock()
	f.listCalls++
	var out []File
	for _, id := range f.log {
		file := f.files[id].File
		if slices.Contains(file.Parents, folderID) && file.MIMEType != folderMIME && file.ModifiedTime.After(since) &&
			!slices.ContainsFunc(out, func(o File) bool { return o.ID == id }) {
			out = append(out, file)
		}
	}
	return out, "", nil
}

func (c *fakeDriveClient) Download(_ context.Context, id string, limit int64) ([]byte, error) {
	if err := c.auth(); err != nil {
		return nil, err
	}
	f := c.f
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok {
		return nil, fmt.Errorf("drive: api status %d", 404)
	}
	f.downloads[id]++
	if int64(len(file.content)) > limit {
		return nil, errDownloadTooLarge
	}
	return slices.Clone(file.content), nil
}

func (f *fakeDrive) downloadCount(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.downloads[id]
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	tokens *fakeTokens
	drive  *fakeDrive
	sink   *dbSink
	clock  *clock.Fake
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tokens: &fakeTokens{}, drive: newFakeDrive(t),
		clock: clock.NewFake(t0)}
	f.sink = &dbSink{db: d}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	outbox := events.NewOutbox(catalog, f.jobs, f.clock)
	f.svc = NewService(d, outbox, f.jobs, f.tokens, f.drive, f.sink, f.clock, discard)
	return f
}

// eventKinds lists the kinds of events visible in s, oldest first.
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
