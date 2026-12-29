package emergency

import (
	"context"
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

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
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

func (r *recordingInserter) notices() []NoticeArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []NoticeArgs
	for _, a := range r.args {
		if n, ok := a.(NoticeArgs); ok {
			out = append(out, n)
		}
	}
	return out
}

// fakeTasks dedupes by key per owner like the tasks module.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
}

func newFakeTasks() *fakeTasks {
	return &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	_, existed := f.tasks[k]
	if !existed {
		f.tasks[k] = t
	}
	return uuid.New(), !existed, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	if _, ok := f.tasks[k]; ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

// open lists the owner's open to-dos by key prefix.
func (f *fakeTasks) open(s scope.Scope, prefix string) []tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasksport.NewTask
	for k, t := range f.tasks {
		if !f.closed[k] && len(k) > 37 && k[:36] == s.UserID.String() && len(t.DedupeKey) >= len(prefix) &&
			t.DedupeKey[:len(prefix)] == prefix {
			out = append(out, t)
		}
	}
	return out
}

// fakeSource serves candidates per caller, the way RLS would: own rows and household ones. A
// misbehaving row (another member's private one) can be added to prove the service drops it.
type fakeSource struct {
	mu     sync.Mutex
	prefix string
	by     map[uuid.UUID][]Candidate
	fail   bool
}

func (f *fakeSource) Prefix() string { return f.prefix }

func (f *fakeSource) Candidates(_ context.Context, s scope.Scope) ([]Candidate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("source down")
	}
	return append([]Candidate(nil), f.by[s.UserID]...), nil
}

func (f *fakeSource) set(user uuid.UUID, cs ...Candidate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.by[user] = cs
}

type fixture struct {
	db       *dbtest.DB
	hh       dbtest.Household
	jobs     *recordingInserter
	tasks    *fakeTasks
	accounts *fakeSource
	clock    *clock.Fake
	svc      *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		accounts: &fakeSource{prefix: PrefixAccount, by: map[uuid.UUID][]Candidate{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs,
		Sources: []Source{f.accounts}, Tasks: f.tasks, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func at(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t.Add(10 * time.Hour)
}

func account(owner uuid.UUID, id, title string, shared bool) Candidate {
	return Candidate{SourceKey: SourceKey(PrefixAccount, id), Section: SectionAccounts, Title: title, OwnerID: owner,
		Shared: shared, Fields: []Field{{Key: "provider", Value: "Sparkasse"}, {Key: "iban_tail", Value: "…1234"},
			{Key: "account_kind", Value: "checking"}}}
}
