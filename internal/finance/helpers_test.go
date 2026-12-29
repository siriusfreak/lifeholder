package finance

import (
	"context"
	"crypto/rand"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// recordingInserter stands in for River: it records what would have been enqueued.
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

func jobsOf[T river.JobArgs](r *recordingInserter) []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []T
	for _, a := range r.args {
		if t, ok := a.(T); ok {
			out = append(out, t)
		}
	}
	return out
}

func testSealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	s, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakeProvider is a scripted BankProvider.
type fakeProvider struct {
	mu        sync.Mutex
	session   Session
	sessErr   []error // returned by CreateSession in order, then success
	txs       []RawTransaction
	txErr     error
	balances  []Balance
	codes     []string
	deleted   []string
	auths     []AuthRequest
	txCalls   int
	lastPSU   *PSU
	lastRange [2]time.Time
	// refuseBefore makes a range starting earlier fail like a bank refusing old history.
	refuseBefore time.Time
	// aspsps replaces the bank list; authErr fails StartAuth.
	aspsps    []ASPSP
	aspspsErr error
	authErr   error
}

func (f *fakeProvider) ASPSPs(context.Context, string) ([]ASPSP, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.aspspsErr != nil {
		return nil, f.aspspsErr
	}
	if f.aspsps != nil {
		return f.aspsps, nil
	}
	return []ASPSP{{Name: "Musterbank", Country: "DE", MaxConsent: 90 * 24 * time.Hour}}, nil
}

func (f *fakeProvider) StartAuth(_ context.Context, r AuthRequest) (AuthStart, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.authErr != nil {
		return AuthStart{}, f.authErr
	}
	f.auths = append(f.auths, r)
	return AuthStart{URL: "https://bank.example/auth?state=" + r.State, AuthorizationID: "auth-1"}, nil
}

func (f *fakeProvider) CreateSession(_ context.Context, code string) (Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.codes = append(f.codes, code)
	if len(f.sessErr) > 0 {
		err := f.sessErr[0]
		f.sessErr = f.sessErr[1:]
		return Session{}, err
	}
	return f.session, nil
}

func (f *fakeProvider) DeleteSession(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, id)
	return nil
}

func (f *fakeProvider) Balances(context.Context, string, *PSU) ([]Balance, error) {
	return f.balances, nil
}

func (f *fakeProvider) Transactions(_ context.Context, _ string, from, to time.Time, psu *PSU) ([]RawTransaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txCalls++
	f.lastPSU, f.lastRange = psu, [2]time.Time{from, to}
	if from.Before(f.refuseBefore) {
		return nil, &ProviderError{Status: 422, Code: "WRONG_TRANSACTIONS_PERIOD"}
	}
	return f.txs, f.txErr
}

// fakeExtractor answers every batch through fn and counts calls.
type fakeExtractor struct {
	mu    sync.Mutex
	calls int
	texts []string
	fn    func(req llm.ExtractRequest) (*llm.Extraction, error)
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	f.calls++
	f.texts = append(f.texts, req.Text)
	f.mu.Unlock()
	return f.fn(req)
}

type fixture struct {
	db       *dbtest.DB
	hh       dbtest.Household
	jobs     *recordingInserter
	clock    *clock.Fake
	svc      *Service
	bank     *Bank
	provider *fakeProvider
	sealer   *crypto.Sealer
	outbox   *events.Outbox
	start    *testStart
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

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, clock: clock.NewFake(t0),
		provider: &fakeProvider{}, sealer: testSealer(t), start: &testStart{at: identport.DefaultHistoryStart}}
	catalog, err := events.NewCatalog(append(KindSpecs(), reconcileKindSpecs()...)...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(catalog, f.jobs, f.clock)
	f.svc = NewService(d, f.outbox, f.jobs, f.clock, nil, ServiceConfig{HistoryStart: f.start}, discard)
	f.bank = NewBank(d, f.svc, f.provider, f.sealer, f.jobs, f.clock,
		BankConfig{RedirectURL: "https://lh.example/api/bank/callback"}, discard)
	return f
}

func (f *fixture) categorizer(e embed.Embedder, x Extractor) *Categorizer {
	return NewCategorizer(f.db, f.outbox, f.jobs, e, x, f.clock, CategorizerConfig{}, discard)
}

// fakeEmbedder is a bag-of-words embedder (embed.Fake) where texts containing an aliased
// substring embed as one canonical text, so "near duplicates" are under the test's control.
type fakeEmbedder struct {
	fake  *embed.Fake
	alias [][2]string
	calls int
}

func newFakeEmbedder() *fakeEmbedder { return &fakeEmbedder{fake: embed.NewFake(256)} }

func (e *fakeEmbedder) on(sub, canonical string) *fakeEmbedder {
	e.alias = append(e.alias, [2]string{sub, canonical})
	return e
}

func (e *fakeEmbedder) Model() string { return "fake" }
func (e *fakeEmbedder) Dim() int      { return e.fake.Dim() }
func (e *fakeEmbedder) EmbedDocuments(ctx context.Context, texts []string) ([][]float32, error) {
	e.calls++
	in := make([]string, len(texts))
	for i, t := range texts {
		in[i] = t
		for _, a := range e.alias {
			if strings.Contains(t, a[0]) {
				in[i] = a[1]
				break
			}
		}
	}
	return e.fake.EmbedDocuments(ctx, in)
}
func (e *fakeEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	return e.fake.EmbedQuery(ctx, text)
}

// account creates a file account owned by s.
func (f *fixture) account(t *testing.T, s scope.Scope, iban string, v scope.Visibility) Account {
	t.Helper()
	var a Account
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		id, err := insertAccount(context.Background(), tx, s, newAccount{source: AccountFile, visibility: v, iban: iban,
			name: "Konto " + iban[len(iban)-4:], currency: "EUR"})
		if err != nil {
			return err
		}
		a, err = getAccount(context.Background(), tx, id, false)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// ingest stores raws into a (owned by s) and returns the new transaction ids, newest first.
func (f *fixture) ingest(t *testing.T, s scope.Scope, a Account, raws ...RawTransaction) ingestResult {
	t.Helper()
	return f.ingestFrom(t, s, a, TxCSV, raws...)
}

func (f *fixture) ingestFrom(t *testing.T, s scope.Scope, a Account, src TxSource, raws ...RawTransaction) ingestResult {
	t.Helper()
	var res ingestResult
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		res, err = f.svc.ingest(context.Background(), tx, a, nil, src, raws, "user", time.Time{})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func raw(date string, amount, counterparty, purpose string) RawTransaction {
	d, _ := time.Parse(time.DateOnly, date)
	return RawTransaction{BookingDate: d, Amount: decimal.RequireFromString(amount), Currency: "EUR",
		Counterparty: counterparty, Purpose: purpose}
}

func (f *fixture) txs(t *testing.T, s scope.Scope, filter TxFilter) []Transaction {
	t.Helper()
	page, err := f.svc.ListTransactions(context.Background(), s, filter)
	if err != nil {
		t.Fatal(err)
	}
	return page.Items
}

func byCounterparty(txs []Transaction, name string) (Transaction, bool) {
	for _, t := range txs {
		if t.Counterparty == name {
			return t, true
		}
	}
	return Transaction{}, false
}

func (f *fixture) eventKinds(t *testing.T, s scope.Scope, subject uuid.UUID) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events WHERE subject_id = $1 ORDER BY id`, subject)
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
