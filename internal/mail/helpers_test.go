package mail

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// recordingInserter stands in for River: it records what would have been enqueued.
type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
	opts []*river.InsertOpts
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	r.opts = append(r.opts, opts)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		res, _ := r.InsertTx(ctx, tx, p.Args, p.InsertOpts)
		out[i] = res
	}
	return out, nil
}

func jobsOf[T river.JobArgs](r *recordingInserter) []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []T
	for _, a := range r.args {
		if v, ok := a.(T); ok {
			out = append(out, v)
		}
	}
	return out
}

func (r *recordingInserter) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args, r.opts = nil, nil
}

// fakeGoogle is an in-memory Google: the identity provider (port.AccountProvider: code exchange,
// refresh, revocation) and the slice of the mailbox API the module uses (port.Mailbox). The HTTP
// adapters themselves are the google and gmail plugins' and are tested there.
type fakeGoogle struct {
	mu        sync.Mutex
	grants    map[string]grant // code -> grant
	revoked   map[string]bool  // refresh tokens answering invalid_grant
	refreshes int
	verifiers []string

	historyID   uint64
	historyGone bool
	history     []histEntry
	messages    map[string]fakeMsg
	labels      []Label
	modifies    []modifyCall
	nextLabel   int
	calls       []string
	failGet     string // a message id whose get answers a server error
}

var _ port.AccountProvider = (*fakeGoogle)(nil)

type grant struct {
	sub, email, refresh string
	scopes              []string
}

type histEntry struct {
	id  uint64
	msg string
}

type fakeMsg struct {
	thread string
	at     time.Time
	labels []string
	raw    []byte
}

type modifyCall struct {
	id          string
	add, remove []string
}

func newFakeGoogle() *fakeGoogle {
	return &fakeGoogle{grants: map[string]grant{}, revoked: map[string]bool{}, messages: map[string]fakeMsg{}, historyID: 1000}
}

// errFakeGoogle is the fake's answer to a request Google would refuse.
var errFakeGoogle = errors.New("fake google: refused")

// AuthCodeURL implements port.AccountProvider: the state and what was asked for, as query values.
func (f *fakeGoogle) AuthCodeURL(redirectURL, state, verifier string, scopes []string) string {
	return "https://accounts.google.example/auth?" + url.Values{"state": {state}, "redirect_uri": {redirectURL},
		"scope": {strings.Join(scopes, " ")}, "code_challenge": {verifier}}.Encode()
}

// Exchange implements port.AccountProvider.
func (f *fakeGoogle) Exchange(_ context.Context, _, code, verifier string) (port.Grant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.grants[code]
	if !ok || verifier == "" {
		return port.Grant{}, errFakeGoogle
	}
	f.verifiers = append(f.verifiers, verifier)
	return port.Grant{Subject: g.sub, Email: strings.ToLower(g.email), Scopes: slices.Clone(g.scopes), RefreshToken: g.refresh}, nil
}

// TokenSource implements port.AccountProvider: a revoked refresh token answers ErrNeedsReauth.
func (f *fakeGoogle) TokenSource(refresh string) oauth2.TokenSource {
	return fakeSource(func() (*oauth2.Token, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.refreshes++
		if f.revoked[refresh] {
			return nil, fmt.Errorf("fake google: invalid_grant: %w", port.ErrNeedsReauth)
		}
		return &oauth2.Token{AccessToken: "at-refreshed", TokenType: "Bearer", Expiry: time.Now().Add(time.Hour)}, nil
	})
}

type fakeSource func() (*oauth2.Token, error)

func (s fakeSource) Token() (*oauth2.Token, error) { return s() }

// Revoke implements port.AccountProvider.
func (f *fakeGoogle) Revoke(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revoked[token] = true
	return nil
}

// open is the fake's mailbox factory: every call first takes a token from ts, as the HTTP client
// does, so a revoked grant fails the call.
func (f *fakeGoogle) open(_ context.Context, ts oauth2.TokenSource) (Gmail, error) {
	return &fakeMailbox{f: f, ts: ts}, nil
}

type fakeMailbox struct {
	f  *fakeGoogle
	ts oauth2.TokenSource
}

var _ Gmail = (*fakeMailbox)(nil)

// auth takes a token and locks the fake; the caller unlocks.
func (b *fakeMailbox) auth() error {
	if _, err := b.ts.Token(); err != nil {
		return err
	}
	b.f.mu.Lock()
	return nil
}

func (b *fakeMailbox) Profile(context.Context) (uint64, error) {
	if err := b.auth(); err != nil {
		return 0, err
	}
	defer b.f.mu.Unlock()
	b.f.calls = append(b.f.calls, "profile")
	return b.f.historyID, nil
}

func (b *fakeMailbox) ListMessageIDs(_ context.Context, query, pageToken string, max int) ([]string, string, error) {
	if err := b.auth(); err != nil {
		return nil, "", err
	}
	f := b.f
	defer f.mu.Unlock()
	f.calls = append(f.calls, "list "+query)
	after, before := int64(0), int64(math.MaxInt64)
	for _, term := range strings.Fields(query) {
		if v, ok := strings.CutPrefix(term, "after:"); ok {
			after, _ = strconv.ParseInt(v, 10, 64)
		}
		if v, ok := strings.CutPrefix(term, "before:"); ok {
			before, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	var ids []string
	for id, m := range f.messages {
		if m.at.Unix() > after && m.at.Unix() < before {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return f.messages[ids[i]].at.After(f.messages[ids[j]].at) })
	start, _ := strconv.Atoi(pageToken)
	end := min(start+max, len(ids))
	next := ""
	if end < len(ids) {
		next = strconv.Itoa(end)
	}
	return slices.Clone(ids[start:end]), next, nil
}

func (b *fakeMailbox) GetRaw(_ context.Context, id string) (RawMessage, error) {
	if err := b.auth(); err != nil {
		return RawMessage{}, err
	}
	f := b.f
	defer f.mu.Unlock()
	if id == f.failGet {
		return RawMessage{}, jobs.Safe("gmail api error Internal Server Error", errFakeGoogle)
	}
	m, ok := f.messages[id]
	if !ok {
		return RawMessage{}, ErrMessageGone
	}
	return RawMessage{ID: id, ThreadID: m.thread, InternalAt: time.UnixMilli(m.at.UnixMilli()).UTC(),
		LabelIDs: slices.Clone(m.labels), Raw: slices.Clone(m.raw)}, nil
}

func (b *fakeMailbox) History(_ context.Context, startID uint64, _ string) ([]string, string, uint64, error) {
	if err := b.auth(); err != nil {
		return nil, "", 0, err
	}
	f := b.f
	defer f.mu.Unlock()
	f.calls = append(f.calls, "history "+strconv.FormatUint(startID, 10))
	if f.historyGone {
		return nil, "", 0, ErrHistoryGone
	}
	var added []string
	for _, h := range f.history {
		if h.id > startID {
			added = append(added, h.msg)
		}
	}
	return added, "", f.historyID, nil
}

func (b *fakeMailbox) Labels(context.Context) ([]Label, error) {
	if err := b.auth(); err != nil {
		return nil, err
	}
	defer b.f.mu.Unlock()
	return slices.Clone(b.f.labels), nil
}

func (b *fakeMailbox) CreateLabel(_ context.Context, name string) (Label, error) {
	if err := b.auth(); err != nil {
		return Label{}, err
	}
	f := b.f
	defer f.mu.Unlock()
	f.nextLabel++
	l := Label{ID: fmt.Sprintf("Label_%d", f.nextLabel), Name: name}
	f.labels = append(f.labels, l)
	return l, nil
}

func (b *fakeMailbox) ModifyLabels(_ context.Context, id string, add, remove []string) ([]string, error) {
	if err := b.auth(); err != nil {
		return nil, err
	}
	f := b.f
	defer f.mu.Unlock()
	m, ok := f.messages[id]
	if !ok {
		return nil, ErrMessageGone
	}
	f.modifies = append(f.modifies, modifyCall{id: id, add: add, remove: remove})
	labels := slices.DeleteFunc(slices.Clone(m.labels), func(l string) bool { return slices.Contains(remove, l) })
	for _, l := range add {
		if !slices.Contains(labels, l) {
			labels = append(labels, l)
		}
	}
	m.labels = labels
	f.messages[id] = m
	return slices.Clone(labels), nil
}

// addMessage stores a message and records it in history.
func (f *fakeGoogle) addMessage(id string, at time.Time, labels []string, raw string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.messages[id] = fakeMsg{thread: id, at: at, labels: labels, raw: []byte(raw)}
	f.historyID++
	f.history = append(f.history, histEntry{id: f.historyID, msg: id})
}

func testSealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	s, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func testConfig() Config {
	return Config{RedirectURL: "https://lh.example/api/google/callback", StateKey: []byte("0123456789abcdef0123456789abcdef"),
		SyncInterval: DefaultSyncInterval, LLMFallbackEnabled: true, LLMModel: DefaultLLMModel}
}

// testStart is a settable "load data since" date (identity/port.HistoryStart).
type testStart struct {
	mu sync.Mutex
	at time.Time
}

func (s *testStart) HistoryStart(context.Context, scope.Scope) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.at, nil
}

func (s *testStart) set(t time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = t
}

// fixture is a database-backed module with a fake Google.
type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	clock  *clock.Fake
	outbox *events.Outbox
	blobs  *blob.Memory
	google *fakeGoogle
	cfg    Config
	start  *testStart
	g      *Google
	syncer *Syncer
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, clock: clock.NewFake(t0), blobs: blob.NewMemory(nil)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(catalog, f.jobs, f.clock)
	f.google = newFakeGoogle()
	f.cfg = testConfig()
	f.g = NewGoogle(f.cfg, GoogleDeps{DB: d, Sealer: testSealer(t), Publisher: f.outbox, Jobs: f.jobs, Blobs: f.blobs,
		Provider: f.google, Now: f.clock.Now, Logger: discard})
	f.start = &testStart{at: t0.AddDate(0, 0, -30)}
	f.syncer = NewSyncer(SyncerDeps{DB: d, Google: f.g, Gmail: f.google.open, Blobs: f.blobs,
		Publisher: f.outbox, Jobs: f.jobs, HistoryStart: f.start, Now: f.clock.Now, Logger: discard})
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	f.svc = NewService(d, f.outbox, f.jobs, nil, f.clock.Now).WithLocation(berlin)
	return f
}

// link runs connect + callback for s with a Google account (sub, email) granting caps.
func (f *fixture) link(t *testing.T, s scope.Scope, sub, email string, caps ...port.Capability) (LinkResult, error) {
	t.Helper()
	u, err := f.g.ConnectURL(context.Background(), s, caps)
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(u)
	state := parsed.Query().Get("state")
	code := "code-" + uuid.NewString()
	f.google.mu.Lock()
	f.google.grants[code] = grant{sub: sub, email: email, refresh: "rt-" + sub, scopes: scopesFor(caps)}
	f.google.mu.Unlock()
	return f.g.Callback(context.Background(), s, code, state, "")
}

func (f *fixture) mustLink(t *testing.T, s scope.Scope, sub string, caps ...port.Capability) Account {
	t.Helper()
	res, err := f.link(t, s, sub, sub+"@example.com", caps...)
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	return res.Account
}

// eventKinds lists the kinds of events visible in s, oldest first.
func (f *fixture) eventKinds(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events ORDER BY created_at, id`)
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

// ingest stores one message as the syncer would and returns the email id.
func (f *fixture) ingest(t *testing.T, s scope.Scope, acc Account, gmailID, raw string, labels ...string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	created, err := f.syncer.ingest(ctx, s, acc, RawMessage{ID: gmailID, ThreadID: gmailID, InternalAt: t0.Add(-time.Hour),
		LabelIDs: labels, Raw: []byte(raw)}, "llm_live")
	if err != nil || !created {
		t.Fatalf("ingest %s: created=%v err=%v", gmailID, created, err)
	}
	var id uuid.UUID
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id FROM emails WHERE gmail_id = $1`, gmailID).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// rawMail builds a small RFC 5322 message.
func rawMail(from, subject, body string, headers ...string) string {
	h := "From: " + from + "\r\nTo: me@example.com\r\nSubject: " + subject + "\r\nDate: Wed, 18 Nov 2026 18:42:00 +0100\r\n" +
		"MIME-Version: 1.0\r\n"
	for _, x := range headers {
		h += x + "\r\n"
	}
	return h + "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
}

// pdfBytes is a minimal PDF.
var pdfBytes = []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF\n")

// rawMailWithPDF builds a multipart message with an HTML body and a PDF attachment.
func rawMailWithPDF(from, subject, html string) string {
	b := "BOUNDARY42"
	return "From: " + from + "\r\nTo: me@example.com\r\nSubject: " + subject + "\r\nDate: Wed, 18 Nov 2026 18:42:00 +0100\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=" + b + "\r\n\r\n" +
		"--" + b + "\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + html + "\r\n" +
		"--" + b + "\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"Rechnung.pdf\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(pdfBytes) + "\r\n" +
		"--" + b + "--\r\n"
}
