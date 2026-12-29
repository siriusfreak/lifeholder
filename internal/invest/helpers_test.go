package invest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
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
		if x, ok := a.(T); ok {
			out = append(out, x)
		}
	}
	return out
}

// fakeFlex answers Fetch with a scripted statement or error, or per range through respond.
type fakeFlex struct {
	mu         sync.Mutex
	body       []byte
	err        error
	respond    func(r FlexRange) ([]byte, error)
	token, qid string
	calls      int
	ranges     []FlexRange
}

func (f *fakeFlex) Fetch(_ context.Context, token, queryID string, r FlexRange) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.token, f.qid = token, queryID
	f.ranges = append(f.ranges, r)
	if f.respond != nil {
		return f.respond(r)
	}
	return f.body, f.err
}

// fakeDocs keeps broker files in memory, per owner, with a documents row for the foreign keys
// (same bytes, same document: like the documents module).
type fakeDocs struct {
	db    *dbtest.DB
	mu    sync.Mutex
	files map[uuid.UUID]struct {
		owner uuid.UUID
		data  []byte
	}
}

func (f *fakeDocs) StoreBrokerFile(_ context.Context, s scope.Scope, file BrokerFile) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[uuid.UUID]struct {
			owner uuid.UUID
			data  []byte
		}{}
	}
	sum := sha256.Sum256(file.Data)
	var id uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
			mime_type, size_bytes, filename, title, source) VALUES ($1, $2, $3, $4, $5, 'application/pdf', $6, $7, 'Broker PDF', 'broker')
			ON CONFLICT (owner_id, sha256) DO UPDATE SET title = documents.title RETURNING id`,
			s.UserID, s.HouseholdID, string(file.Visibility), uuid.New(), sum[:], len(file.Data), file.Filename).Scan(&id)
	})
	if err != nil {
		return uuid.Nil, err
	}
	f.files[id] = struct {
		owner uuid.UUID
		data  []byte
	}{s.UserID, bytes.Clone(file.Data)}
	return id, nil
}

func (f *fakeDocs) OpenBrokerFile(_ context.Context, s scope.Scope, id uuid.UUID) ([]byte, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok || file.owner != s.UserID {
		return nil, "", ErrNotFound
	}
	return file.data, "application/pdf", nil
}

// fakeExtractor returns a scripted extraction and records the request.
type fakeExtractor struct {
	mu   sync.Mutex
	json string
	err  error
	req  llm.ExtractRequest
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.req = req
	if f.err != nil {
		return nil, f.err
	}
	return &llm.Extraction{JSON: json.RawMessage(f.json), Provider: "fake", Model: "fake"}, nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	clock  *clock.Fake
	sealer *crypto.Sealer
	flex   *fakeFlex
	docs   *fakeDocs
	ex     *fakeExtractor
	svc    *Service
}

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.New(t)
	f := &fixture{db: db, hh: db.SeedHousehold(t), jobs: &recordingInserter{}, clock: clock.NewFake(t0),
		flex: &fakeFlex{}, docs: &fakeDocs{db: db}, ex: &fakeExtractor{}}
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	f.sealer = sealer
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = NewService(db, events.NewOutbox(catalog, f.jobs, f.clock), f.jobs, sealer, f.docs, f.clock, discard)
	if err := f.svc.UseBrokerSources(testBrokerSources(f.flex)...); err != nil {
		t.Fatal(err)
	}
	f.svc.vocab.UseVocabulary(testVocabulary(t))
	return f
}

// testVocabulary is invest's vocabulary with the broker plugins' keys (as their manifests declare
// them).
func testVocabulary(t *testing.T) *vocab.Registry {
	t.Helper()
	plugin := func(unit, broker, source string, price bool) vocab.Declared {
		e := vocab.Values(SetBroker, broker)
		e = append(e, vocab.Values(SetImportSource, source)...)
		e = append(e, vocab.Values(SetEventSource, source)...)
		if price {
			e = append(e, vocab.Values(SetPriceSource, source)...)
		}
		return vocab.Declared{Unit: unit, Entries: e}
	}
	return vocabtest.Registry(t, vocabtest.Owner("invest", &Module{}),
		plugin("ibkr", "ibkr", "ibkr_flex", true),
		plugin("traderepublic", "trade_republic", "tr_csv", false),
		plugin("equateplus", "equateplus", "equateplus_csv", false))
}

// testBrokerSources stand in for the broker plugins (the core's tests import no plugin): IBKR's
// feed is the fixture's fake and its statements are read as JSON (testdata/flex/<name>.json is what
// plugins/ibkr reads from its testdata/flex/<name>.xml), Trade Republic's file is read as a batch
// in JSON (testdata/tr_export.batch.json is what plugins/traderepublic reads from its
// tr_export.csv), EquatePlus's files are read as JSON too (jsonPlan: testdata/eqp/*.json is what
// plugins/equateplus reads from the files they stand in for).
func testBrokerSources(flex FlexFetcher) []BrokerSource {
	return []BrokerSource{
		{Broker: BrokerIBKR, Unit: "ibkr", Feed: flex, ReadFeed: jsonFeed},
		{Broker: BrokerTradeRepublic, Unit: "traderepublic", Statement: jsonStatement},
		{Broker: BrokerEquatePlus, Unit: "equateplus", Plan: jsonPlan{}, MatchVest: testMatchVest},
	}
}

// planStandIn is a share plan's file as the stand-in reads it: one part is set (the envelope
// plugins/equateplus writes its stand-ins in).
type planStandIn struct {
	Plan         *PlanFile           `json:"plan,omitempty"`
	Schedule     []UpcomingVest      `json:"schedule,omitempty"`
	Confirmation *EquatePlusTransfer `json:"confirmation,omitempty"`
	Extraction   *EquatePlusFile     `json:"extraction,omitempty"`
}

// The placeholders of an extraction's stand-in (plugins/equateplus standin_test.go).
const (
	standInDocument = "00000000-0000-0000-0000-000000000000"
	standInISIN     = "{isin}"
)

// jsonPlan reads plan files in JSON: the test's stand-in for the equateplus plugin's reader.
type jsonPlan struct{}

func readPlanFixture(data []byte) planStandIn {
	var p planStandIn
	_ = json.Unmarshal(data, &p)
	return p
}

func (jsonPlan) ReadPlan(data []byte, _ EquatePlusOptions) (PlanFile, error) {
	p := readPlanFixture(data)
	if p.Plan == nil {
		return PlanFile{}, fmt.Errorf("%w: not a test plan file", ErrBadFile)
	}
	return *p.Plan, nil
}

func (jsonPlan) ReadAllocations(data []byte) (EquatePlusAllocations, bool, error) {
	p := readPlanFixture(data)
	if p.Plan == nil || p.Plan.Kind != PlanAllocations || p.Plan.Allocations == nil {
		return EquatePlusAllocations{}, false, nil
	}
	return *p.Plan.Allocations, true, nil
}

func (jsonPlan) ReadSchedule(data []byte) ([]UpcomingVest, error) {
	p := readPlanFixture(data)
	if len(p.Schedule) == 0 {
		return nil, fmt.Errorf("%w: not a test schedule", ErrBadFile)
	}
	return p.Schedule, nil
}

func (jsonPlan) ReadConfirmation(pages []string) (EquatePlusTransfer, bool, error) {
	if len(pages) != 1 {
		return EquatePlusTransfer{}, false, nil
	}
	p := readPlanFixture([]byte(pages[0]))
	if p.Confirmation == nil {
		return EquatePlusTransfer{}, false, nil
	}
	return *p.Confirmation, true, nil
}

// testPlanTask is the stand-in's extraction task.
const testPlanTask = "equateplus_pdf.v1"

func (jsonPlan) Extraction() PlanExtraction {
	return PlanExtraction{Task: testPlanTask, Instructions: "test", Schema: json.RawMessage(`{"type":"object"}`)}
}

// ReadExtraction reads the rows of an extraction's stand-in, with the document and the account's
// security in place of the placeholders.
func (jsonPlan) ReadExtraction(raw json.RawMessage, documentID uuid.UUID, defISIN string) (EquatePlusFile, error) {
	p := readPlanFixture(raw)
	if p.Extraction == nil {
		return EquatePlusFile{}, fmt.Errorf("%w: not a test extraction", ErrBadFile)
	}
	f := *p.Extraction
	f.Rows = slices.Clone(f.Rows)
	for i := range f.Rows {
		f.Rows[i].SourceID = strings.ReplaceAll(f.Rows[i].SourceID, standInDocument, documentID.String())
		if f.Rows[i].ISIN == standInISIN {
			if defISIN == "" {
				return EquatePlusFile{}, fmt.Errorf("%w: the document names no ISIN", ErrBadFile)
			}
			f.Rows[i].ISIN = defISIN
		}
	}
	return f, nil
}

// testMatchVest stands in for plugins/equateplus's MatchVest (the same rule: the plan's tax against
// a payslip's sell-to-cover, else the value, at the ECB rate of the best day of the payslip's
// window; within 5 % (the value within 10 %), the next 1 % worse). TestVestMatchStandIn checks that
// it gives the plugin's answers (testdata/eqp/vest_matches.json).
func testMatchVest(a EquatePlusAllocations, vests []PayslipVest, rates fxport.Table, day *time.Time) ([]VestFit, int, bool) {
	var ranked []VestFit
	for i, v := range vests {
		if v.Purchase || !v.Value.IsPositive() || (day != nil && (day.Before(v.From) || day.After(v.To))) {
			continue
		}
		var best *VestFit
		for d := v.From; !d.After(v.To); d = d.AddDate(0, 0, 1) {
			if day != nil {
				d = *day
			}
			perEUR := decimal.NewFromInt(1)
			if !fxport.IsEUR(a.Currency) {
				q, ok := rates.Rate(a.Currency, d)
				if !ok || !q.PerEUR.IsPositive() {
					if day != nil {
						break
					}
					continue
				}
				perEUR = q.PerEUR
			}
			m := VestFit{Index: i, ValueOff: relOff(a.Value().Div(perEUR), v.Value)}
			m.Score = m.ValueOff
			if v.SoldToCover != nil && v.SoldToCover.IsPositive() && a.Tax.IsPositive() {
				off := relOff(a.Tax.Div(perEUR), *v.SoldToCover)
				m.TaxOff, m.Score = &off, off
			}
			if best == nil || m.Score.LessThan(best.Score) {
				best = &m
			}
			if day != nil {
				break
			}
		}
		if best != nil {
			ranked = append(ranked, *best)
		}
	}
	slices.SortStableFunc(ranked, func(x, y VestFit) int { return x.Score.Cmp(y.Score) })
	switch {
	case len(ranked) == 0 || ranked[0].Score.GreaterThan(d("0.05")) || ranked[0].ValueOff.GreaterThan(d("0.10")):
		return ranked, -1, false
	case len(ranked) > 1 && ranked[1].Score.Sub(ranked[0].Score).LessThan(d("0.01")):
		return ranked, -1, true
	}
	return ranked, ranked[0].Index, false
}

// testdata is a test file's content (for package-level fixtures).
func testdata(name string) string {
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// jsonFeed reads Flex statements in JSON: the test's stand-in for the ibkr plugin's reader.
func jsonFeed(data []byte) ([]FlexStatement, error) {
	var sts []FlexStatement
	if err := json.Unmarshal(data, &sts); err != nil {
		return nil, fmt.Errorf("%w: not test statements", ErrBadFile)
	}
	return sts, nil
}

// flexFixture is one response holding the statements of the named fixtures (testdata/flex/<name>.json),
// in that order.
func flexFixture(t *testing.T, names ...string) []byte {
	t.Helper()
	var all []FlexStatement
	for _, n := range names {
		sts, err := jsonFeed(readFixture(t, "flex/"+n+".json"))
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, sts...)
	}
	return flexResponse(t, all...)
}

// flexResponse is a response holding sts, as the stand-in reads it.
func flexResponse(t *testing.T, sts ...FlexStatement) []byte {
	t.Helper()
	if sts == nil {
		sts = []FlexStatement{}
	}
	b, err := json.Marshal(sts)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// jsonStatement reads a batch in JSON: the test's stand-in for a broker's file reader.
func jsonStatement(data []byte) (Batch, error) {
	var b Batch
	if err := json.Unmarshal(data, &b); err != nil || b.Broker == "" {
		return Batch{}, fmt.Errorf("%w: not a test batch", ErrBadFile)
	}
	return b, nil
}

// eventKinds lists the domain event kinds visible in s, oldest first.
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

func count(kinds []string, kind string) int {
	n := 0
	for _, k := range kinds {
		if k == kind {
			n++
		}
	}
	return n
}
