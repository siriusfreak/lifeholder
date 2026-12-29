package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// Event kinds of the test catalog: the seeded rules' kinds plus a plain one.
var testSpecs = []events.KindSpec{
	{Kind: "shipment.status_changed", SubjectKind: "shipment", Description: "parcel status"},
	{Kind: "finance.consent_expiring", SubjectKind: "bank_connection", Description: "consent ends soon"},
	{Kind: "document.created", SubjectKind: "document", Description: "uploaded"},
	{Kind: "task.created", SubjectKind: "task", Description: "task created"},
	{Kind: KindRuleChanged, SubjectKind: SubjectRule},
	{Kind: KindRunRecorded, SubjectKind: SubjectRun},
	{Kind: "mail.email_received", SubjectKind: "email", Description: "email received"},
}

// fakeAction is a registered action with configurable traits.
type fakeAction struct {
	kind     string
	auto     bool
	internal bool
}

func (a fakeAction) Kind() string { return a.kind }
func (a fakeAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["title"],"properties":{"title":{"type":"string","minLength":1},
		"due":{"type":"string"},"visibility":{"type":"string"},"source_kind":{"type":"string"},"source_id":{"type":"string"},
		"dedupe_key":{"type":"string"},"label":{"type":"string"}}}`)
}
func (a fakeAction) Execute(context.Context, actions.Run) (json.RawMessage, error) { return nil, nil }
func (a fakeAction) Revert(context.Context, actions.Run, json.RawMessage) error    { return nil }
func (a fakeAction) AutoApprove() bool                                             { return a.auto }
func (a fakeAction) External() bool                                                { return !a.internal }

func testRegistry(t *testing.T) *actions.Registry {
	t.Helper()
	r, err := actions.NewRegistry(
		fakeAction{kind: "task.create", auto: true, internal: true},
		labelAction{},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// labelAction stands in for gmail.label: no traits declared → external, approval required.
type labelAction struct{}

func (labelAction) Kind() string { return "gmail.label" }
func (labelAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["label"],"properties":{"label":{"type":"string"}}}`)
}
func (labelAction) Execute(context.Context, actions.Run) (json.RawMessage, error) { return nil, nil }
func (labelAction) Revert(context.Context, actions.Run, json.RawMessage) error    { return nil }

// fakeFacts serves shipment facts from a map.
type fakeFacts struct {
	mu    sync.Mutex
	byID  map[uuid.UUID]map[string]any
	calls int
}

func (f *fakeFacts) SubjectKind() string { return "shipment" }
func (f *fakeFacts) Fields() Fields {
	return Fields{"status": FieldString, "carrier": FieldString, "label": FieldString, "pickup_point": FieldString,
		"days_since_event": FieldInt}
}
func (f *fakeFacts) Facts(_ context.Context, _ scope.Scope, id uuid.UUID) (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	v, ok := f.byID[id]
	if !ok {
		return nil, ErrNotFound
	}
	return v, nil
}

func testCompiler(t *testing.T) *Compiler {
	t.Helper()
	cat, err := events.NewCatalog(testSpecs...)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewCompiler(cat, testRegistry(t), BuiltinPayloads, []SubjectFacts{&fakeFacts{}}, time.UTC, discard)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// recordingInserter stands in for River and remembers what was enqueued.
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

func (r *recordingInserter) runs() []RunArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []RunArgs
	for _, a := range r.args {
		if x, ok := a.(RunArgs); ok {
			out = append(out, x)
		}
	}
	return out
}

func (r *recordingInserter) executes() []actions.ExecuteArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []actions.ExecuteArgs
	for _, a := range r.args {
		if x, ok := a.(actions.ExecuteArgs); ok {
			out = append(out, x)
		}
	}
	return out
}

func (r *recordingInserter) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	facts  *fakeFacts
	clock  *clock.Fake
	outbox *events.Outbox
	mod    *Module
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, clock: clock.NewFake(t0),
		facts: &fakeFacts{byID: map[uuid.UUID]map[string]any{}}}
	cat, err := events.NewCatalog(testSpecs...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(cat, f.jobs, f.clock)
	f.mod, err = New(Deps{DB: d, Publisher: f.outbox, Jobs: f.jobs, Facts: []SubjectFacts{f.facts}, Clock: f.clock,
		Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.mod.Bind(cat, testRegistry(t)); err != nil {
		t.Fatal(err)
	}
	f.svc = f.mod.Service()
	return f
}

// withoutSeeds keeps built-in rules out of tests that count rules, runs and proposals.
func (f *fixture) withoutSeeds() *fixture {
	f.mod.en.seeds.rules = nil
	return f
}

// publish emits an event as its owner and returns it as the dispatcher would load it.
func (f *fixture) publish(t *testing.T, owner scope.Scope, kind, subjectKind string, subject uuid.UUID, v scope.Visibility, payload string, depth int) events.Event {
	t.Helper()
	ctx := context.Background()
	id, _ := uuid.NewV7()
	e := events.Event{ID: id, Kind: kind, SubjectKind: subjectKind, SubjectID: subject, OwnerID: owner.UserID,
		HouseholdID: owner.HouseholdID, Visibility: v, Origin: "ingest", Depth: depth}
	if payload != "" {
		e.Payload = json.RawMessage(payload)
	}
	var out events.Event
	err := f.db.InScope(ctx, owner, func(tx pgx.Tx) error {
		if err := f.outbox.Publish(ctx, tx, e); err != nil {
			return err
		}
		var err error
		out, err = events.Load(ctx, tx, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) count(t *testing.T, s scope.Scope, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), sql, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// work runs RunWorker logic for args in the rule owner's scope (what the scope middleware does).
func (f *fixture) work(t *testing.T, a RunArgs) error {
	t.Helper()
	w := &RunWorker{en: f.mod.en}
	ctx := scope.With(context.Background(), a.Scope())
	return w.Work(ctx, &river.Job[RunArgs]{JobRow: &rivertype.JobRow{Attempt: 1, MaxAttempts: 5}, Args: a})
}

// dispatch runs the handler for e and works every rule job it enqueued.
func (f *fixture) dispatch(t *testing.T, e events.Event) {
	t.Helper()
	f.jobs.reset()
	if err := f.mod.Handler().HandleEvent(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	for _, a := range f.jobs.runs() {
		if err := f.work(t, a); err != nil && !isCancel(err) {
			t.Fatalf("work: %v", err)
		}
	}
}

func isCancel(err error) bool {
	var c *rivertype.JobCancelError
	return errors.As(err, &c)
}

func taskStep(params map[string]any) Step {
	return Step{Action: "task.create", Params: params}
}
