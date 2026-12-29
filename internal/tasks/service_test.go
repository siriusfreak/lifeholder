package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	pport "github.com/siriusfreak/lifeholder/internal/pipelines/port"
	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

type nopInserter struct{}

func (n *nopInserter) InsertTx(context.Context, pgx.Tx, river.JobArgs, *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

type fixture struct {
	db  *dbtest.DB
	hh  dbtest.Household
	svc *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	cat, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{db: d, hh: d.SeedHousehold(t),
		svc: NewService(d, events.NewOutbox(cat, &nopInserter{}, clock.NewFake(t0)), clock.NewFake(t0), discard)}
}

type eventRow struct {
	kind, origin string
	vis          scope.Visibility
	depth        int
	causation    *uuid.UUID
}

func (f *fixture) eventsFor(t *testing.T, s scope.Scope, subject uuid.UUID) []eventRow {
	t.Helper()
	var out []eventRow
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind, origin, visibility, depth, causation_id FROM events WHERE subject_id = $1 ORDER BY id`, subject)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e eventRow
			var v string
			if err := rows.Scan(&e.kind, &e.origin, &v, &e.depth, &e.causation); err != nil {
				return err
			}
			e.vis = scope.Visibility(v)
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func kinds(rows []eventRow) string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.kind
	}
	return strings.Join(out, ",")
}

func day(s string) *time.Time {
	d, _ := time.Parse(time.DateOnly, s)
	return &d
}

func TestCreateListUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mine, created, err := f.svc.Create(ctx, a, NewTask{Title: "  Steuererklärung  ", Due: day("2026-12-15"), Origin: OriginUser})
	if err != nil || !created || mine.Title != "Steuererklärung" || mine.Due.Format(time.DateOnly) != "2026-12-15" || mine.Status != StatusOpen {
		t.Fatalf("create: %+v %v", mine, err)
	}
	shared, _, err := f.svc.Create(ctx, a, NewTask{Title: "Müll", Visibility: scope.Household, Origin: OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "", Origin: OriginUser}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty title: %v", err)
	}

	// Open tasks: due first, then undated; B sees only the shared one.
	list, err := f.svc.List(ctx, a, ListFilter{Open: true})
	if err != nil || len(list) != 2 || list[0].ID != mine.ID {
		t.Fatalf("A list = %+v %v", list, err)
	}
	if list, _ := f.svc.List(ctx, b, ListFilter{Open: true}); len(list) != 1 || list[0].ID != shared.ID {
		t.Fatalf("B list = %+v", list)
	}
	if list, _ := f.svc.List(ctx, a, ListFilter{Scope: ListHousehold, Open: true}); len(list) != 1 {
		t.Errorf("household filter = %d", len(list))
	}

	// B may complete the shared task (co-owned exception) but not make it private or delete it.
	done := StatusDone
	got, err := f.svc.Update(ctx, b, shared.ID, Patch{Status: &done})
	if err != nil || got.Status != StatusDone || got.CompletedAt == nil {
		t.Fatalf("B completes shared: %+v %v", got, err)
	}
	priv := scope.Private
	if _, err := f.svc.Update(ctx, b, shared.ID, Patch{Visibility: &priv}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B makes it private: %v", err)
	}
	if err := f.svc.Delete(ctx, b, shared.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("B deletes: %v", err)
	}
	if _, err := f.svc.Update(ctx, b, mine.ID, Patch{Status: &done}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B touches A's private task: %v", err)
	}
	if ev := f.eventsFor(t, a, shared.ID); kinds(ev) != "task.created,task.completed" || ev[1].vis != scope.Household {
		t.Errorf("events = %+v", ev)
	}

	// Reopen clears completed_at; clear the due date; closed list.
	open := StatusOpen
	got, err = f.svc.Update(ctx, a, shared.ID, Patch{Status: &open, Due: day("2027-01-02")})
	if err != nil || got.CompletedAt != nil || got.Due == nil {
		t.Fatalf("reopen: %+v %v", got, err)
	}
	got, err = f.svc.Update(ctx, a, shared.ID, Patch{ClearDue: true, Status: &done})
	if err != nil || got.Due != nil {
		t.Fatalf("clear due: %+v %v", got, err)
	}
	if closed, _ := f.svc.List(ctx, a, ListFilter{}); len(closed) != 1 || closed[0].ID != shared.ID {
		t.Errorf("closed = %+v", closed)
	}
	if err := f.svc.Delete(ctx, a, shared.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, a, shared.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted: %v", err)
	}
}

func TestCreatorPortIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	in := port.NewTask{Title: "Verlustbescheinigung anfordern", Due: day("2026-12-15"), SourceKind: "tax_deadline",
		SourceID: uuid.New(), DedupeKey: "tax:verlust:2026"}
	id1, created1, err := f.svc.CreateTask(ctx, f.hh.A, in)
	if err != nil || !created1 {
		t.Fatal(err)
	}
	id2, created2, err := f.svc.CreateTask(ctx, f.hh.A, in)
	if err != nil || created2 || id2 != id1 {
		t.Fatalf("second call: %s %v %v", id2, created2, err)
	}
	// The key is per owner: B gets their own.
	if _, created, err := f.svc.CreateTask(ctx, f.hh.B, in); err != nil || !created {
		t.Errorf("B: %v %v", created, err)
	}
	if ev := f.eventsFor(t, f.hh.A, id1); kinds(ev) != "task.created" || ev[0].origin != "system" {
		t.Errorf("events = %+v", ev)
	}
	if _, _, err := f.svc.CreateTask(ctx, f.hh.A, port.NewTask{Title: "x", SourceKind: "tax_deadline"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("source kind without id: %v", err)
	}
}

// TestCloserPort: CloseTask completes only the caller's own open task with the key, once; a task
// the owner deleted or already finished stays as it is.
func TestCloserPort(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	in := port.NewTask{Title: "Pay", Due: day("2026-12-15"), DedupeKey: "finance.invoice:x"}
	id, _, err := f.svc.CreateTask(ctx, f.hh.A, in)
	if err != nil {
		t.Fatal(err)
	}
	if closed, err := f.svc.CloseTask(ctx, f.hh.B, in.DedupeKey); err != nil || closed {
		t.Fatalf("B closed A's task: %v %v", closed, err)
	}
	if closed, err := f.svc.CloseTask(ctx, f.hh.A, in.DedupeKey); err != nil || !closed {
		t.Fatalf("close: %v %v", closed, err)
	}
	if got, _ := f.svc.Get(ctx, f.hh.A, id); got.Status != StatusDone || got.CompletedAt == nil {
		t.Fatalf("status: %+v", got)
	}
	if closed, err := f.svc.CloseTask(ctx, f.hh.A, in.DedupeKey); err != nil || closed {
		t.Fatalf("second close: %v %v", closed, err)
	}
	if closed, err := f.svc.CloseTask(ctx, f.hh.A, "missing"); err != nil || closed {
		t.Fatalf("missing: %v %v", closed, err)
	}
	if _, err := f.svc.CloseTask(ctx, f.hh.A, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty key: %v", err)
	}
}

type fakeCauses struct{ cause pport.Cause }

func (f fakeCauses) CauseOf(context.Context, pgx.Tx, uuid.UUID) (pport.Cause, bool, error) {
	return f.cause, f.cause.EventID != uuid.Nil, nil
}

// proposal inserts the proposed_actions row an executed action belongs to.
func (f *fixture) proposal(t *testing.T, s scope.Scope) uuid.UUID {
	t.Helper()
	id := uuid.New()
	f.db.MustExec(t, s, `INSERT INTO proposed_actions (id, owner_id, household_id, action_kind, params, origin, status)
		VALUES ($1, lh_user_id(), lh_household_id(), 'task.create', '{}', 'rule', 'approved')`, id)
	return id
}

func TestCreateAction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	trigger := uuid.New()
	act := NewCreateAction(f.svc, fakeCauses{cause: pport.Cause{EventID: trigger, CorrelationID: trigger, Depth: 1}})
	reg, err := actions.NewRegistry(act)
	if err != nil {
		t.Fatal(err)
	}
	source := uuid.New()
	params := `{"title":"Забрать посылку","due":"2026-11-27","visibility":"household","source_kind":"shipment",
		"source_id":"` + source.String() + `","dedupe_key":"pickup:1"}`
	if err := reg.ValidateParams(ActionCreate, json.RawMessage(params)); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{}`, `{"title":""}`, `{"title":"x","due":"tomorrow"}`, `{"title":"x","extra":1}`} {
		if reg.ValidateParams(ActionCreate, json.RawMessage(bad)) == nil {
			t.Errorf("params %s accepted", bad)
		}
	}
	exec := func(proposal uuid.UUID, p string) CreateResult {
		t.Helper()
		var res json.RawMessage
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			var err error
			res, err = act.Execute(ctx, actions.Run{ProposalID: proposal, Scope: a, Params: json.RawMessage(p), Tx: tx})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		var r CreateResult
		_ = json.Unmarshal(res, &r)
		return r
	}
	p1 := f.proposal(t, a)
	r1 := exec(p1, params)
	if !r1.Created {
		t.Fatal("not created")
	}
	if again := exec(p1, params); again != r1 {
		t.Errorf("retry of the same proposal = %+v, want %+v", again, r1)
	}
	task, err := f.svc.Get(ctx, f.hh.B, r1.TaskID)
	if err != nil || task.Origin != OriginAction || task.SourceID != source || task.Due.Format(time.DateOnly) != "2026-11-27" {
		t.Fatalf("task = %+v %v", task, err)
	}
	// The task.created event is one level below the rule's trigger.
	ev := f.eventsFor(t, a, r1.TaskID)
	if len(ev) != 1 || ev[0].depth != 2 || ev[0].causation == nil || *ev[0].causation != trigger || ev[0].origin != "action:"+p1.String() {
		t.Errorf("event = %+v", ev)
	}
	// Another proposal with the same dedupe key reuses the task; reverting it leaves the task.
	p2 := f.proposal(t, a)
	r2 := exec(p2, params)
	if r2.Created || r2.TaskID != r1.TaskID {
		t.Errorf("dedupe = %+v", r2)
	}
	revert := func(proposal uuid.UUID, r CreateResult) {
		t.Helper()
		res, _ := json.Marshal(r)
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return act.Revert(ctx, actions.Run{ProposalID: proposal, Scope: a, Tx: tx}, res)
		}); err != nil {
			t.Fatal(err)
		}
	}
	revert(p2, r2)
	if _, err := f.svc.Get(ctx, a, r1.TaskID); err != nil {
		t.Fatalf("revert of the duplicate removed the task: %v", err)
	}
	revert(p1, r1)
	if _, err := f.svc.Get(ctx, a, r1.TaskID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revert kept the task: %v", err)
	}
	revert(p1, r1) // idempotent
	if !act.AutoApprove() || act.External() {
		t.Error("task.create is internal and auto-approvable")
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		t, _, err := insertTask(ctx, tx, s, NewTask{Title: "x", Visibility: v, Origin: OriginUser}, t0)
		return t.ID, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		_, err := getTask(ctx, tx, id)
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	})
}

func TestValidation(t *testing.T) {
	long := strings.Repeat("ж", maxTitle+1)
	bad := []NewTask{
		{Title: " ", Origin: OriginUser},
		{Title: long, Origin: OriginUser},
		{Title: "x", Origin: "robot"},
		{Title: "x", Origin: OriginUser, Visibility: "public"},
		{Title: "x", Origin: OriginUser, SourceID: uuid.New()},
		{Title: "x", Origin: OriginUser, SourceKind: "Bad Kind", SourceID: uuid.New()},
		{Title: "x", Origin: OriginUser, DedupeKey: strings.Repeat("k", maxKey+1)},
	}
	for i, n := range bad {
		if _, err := n.normalize(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%d: %v", i, err)
		}
	}
	status := Status("later")
	for i, p := range []Patch{{Title: &long}, {Status: &status}, {ClearDue: true, Due: day("2026-01-01")}} {
		if err := p.validate(); !errors.Is(err, ErrInvalid) {
			t.Errorf("patch %d: %v", i, err)
		}
	}
	for _, f := range []ListFilter{{Scope: "everyone"}, {Limit: 201}, {Limit: -1}} {
		if _, err := f.normalize(); !errors.Is(err, ErrInvalid) {
			t.Errorf("filter %+v accepted", f)
		}
	}
}
