package actions_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// taskStatus sets the status of tasks (a co-owned table: a shared task may be changed by either
// member) and reports each change with its visibility, so the tests cover the server's diff,
// classes, the spouse's view and the revert report on real RLS.
type taskStatus struct {
	kind string
	risk actions.Risk
	app  bool // not MCPApplicable
}

type taskStatusParams struct {
	IDs    []uuid.UUID `json:"ids"`
	Status string      `json:"status"`
	Title  string      `json:"title,omitempty"`
}

type taskChange struct {
	ID           uuid.UUID `json:"id"`
	Visibility   string    `json:"visibility"`
	BeforeStatus string    `json:"before_status"`
	AfterStatus  string    `json:"after_status"`
	BeforeTitle  string    `json:"before_title,omitempty"`
	AfterTitle   string    `json:"after_title,omitempty"`
}

func (a taskStatus) Kind() string { return a.kind }
func (taskStatus) DryRunSafe()    {}
func (a taskStatus) BaseRisk() actions.Risk {
	if a.risk == "" {
		return actions.RiskC1
	}
	return a.risk
}
func (taskStatus) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: "task"} }
func (taskStatus) NotUndone() []string        { return []string{"notifications_sent"} }
func (taskStatus) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","required":["ids","status"]}`)
}

func (a taskStatus) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p taskStatusParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, err
	}
	out := []taskChange{}
	for _, id := range p.IDs {
		ch := taskChange{ID: id}
		if err := run.Tx.QueryRow(ctx, `SELECT status, visibility, title FROM tasks WHERE id = $1`, id).
			Scan(&ch.BeforeStatus, &ch.Visibility, &ch.BeforeTitle); err != nil {
			return nil, err
		}
		ch.AfterStatus, ch.AfterTitle = p.Status, ch.BeforeTitle
		if p.Title != "" {
			ch.AfterTitle = p.Title
		}
		if _, err := run.Tx.Exec(ctx, `UPDATE tasks SET status = $2, title = $3,
			completed_at = CASE WHEN $2 = 'open' THEN NULL ELSE COALESCE(completed_at, now()) END WHERE id = $1`,
			id, p.Status, ch.AfterTitle); err != nil {
			return nil, err
		}
		if ch.AfterTitle == ch.BeforeTitle {
			ch.BeforeTitle, ch.AfterTitle = "", ""
		}
		out = append(out, ch)
	}
	return json.Marshal(map[string]any{"changes": out})
}

func (a taskStatus) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r struct{ Changes []taskChange }
	if err := json.Unmarshal(result, &r); err != nil {
		return err
	}
	for _, ch := range r.Changes {
		var now string
		err := run.Tx.QueryRow(ctx, `SELECT status FROM tasks WHERE id = $1`, ch.ID).Scan(&now)
		if errors.Is(err, pgx.ErrNoRows) {
			run.Skip("task:"+ch.ID.String(), actions.SkipDeleted)
			continue
		}
		if err != nil {
			return err
		}
		if now != ch.AfterStatus {
			run.Skip("task:"+ch.ID.String(), actions.SkipChangedSince)
			continue
		}
		if _, err := run.Tx.Exec(ctx, `UPDATE tasks SET status = $2,
			completed_at = CASE WHEN $2 = 'open' THEN NULL ELSE COALESCE(completed_at, now()) END WHERE id = $1`,
			ch.ID, ch.BeforeStatus); err != nil {
			return err
		}
	}
	return nil
}

type applicableTaskStatus struct{ taskStatus }

func (applicableTaskStatus) MCPApplicable() {}

// taskRefs resolves tasks with their visibility, as the tasks module's resolver does.
type taskRefs struct{}

func (taskRefs) Kinds() []string { return []string{"task"} }
func (taskRefs) Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	var out []refs.Ref
	for _, k := range keys {
		var title, vis string
		err := tx.QueryRow(ctx, `SELECT title, visibility FROM tasks WHERE id = $1`, k.ID).Scan(&title, &vis)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, refs.Ref{Kind: k.Kind, ID: k.ID, Title: title, Visibility: scope.Visibility(vis)})
	}
	return out, nil
}

// recorder is an events.Publisher that keeps what was published.
type recorder struct {
	mu  sync.Mutex
	got []events.Event
}

func (r *recorder) Publish(_ context.Context, _ pgx.Tx, e events.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, e)
	return nil
}

func (r *recorder) kinds(id uuid.UUID) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.got {
		if e.SubjectID == id {
			out = append(out, e.Kind+"/"+string(e.Visibility))
		}
	}
	return out
}

type decEnv struct {
	d        *dbtest.DB
	h        dbtest.Household
	svc      *actions.Proposals
	sessions *actions.Sessions
	pub      *recorder
}

func decSetup(t *testing.T) decEnv {
	t.Helper()
	d := dbtest.New(t)
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(applicableTaskStatus{taskStatus{kind: "test.task_status"}},
		taskStatus{kind: "test.task_rule", risk: actions.RiskC3, app: true})
	if err != nil {
		t.Fatal(err)
	}
	svc := actions.NewProposals(d, reg, client)
	pub := &recorder{}
	svc.UsePublisher(pub)
	svc.UseRefs(taskRefs{})
	return decEnv{d: d, h: d.SeedHousehold(t), svc: svc, sessions: actions.NewSessions(d, nil), pub: pub}
}

func (e decEnv) task(t *testing.T, s scope.Scope, vis scope.Visibility, title string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	ctx := context.Background()
	if err := e.d.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO tasks (owner_id, household_id, visibility, title, origin) VALUES ($1, $2, $3, $4, 'user')
			RETURNING id`, s.UserID, s.HouseholdID, string(vis), title).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e decEnv) status(t *testing.T, s scope.Scope, id uuid.UUID) string {
	t.Helper()
	var st string
	ctx := context.Background()
	if err := e.d.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM tasks WHERE id = $1`, id).Scan(&st)
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// mcpToken is an interactive MCP token of s that may apply (an MCP plan of a token its author
// does not have goes to the app).
func (e decEnv) mcpToken(t *testing.T, s scope.Scope) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := e.d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint, scopes, mode,
			allow_write) VALUES ($1, $2, 'Ноутбук', sha256(gen_random_uuid()::text::bytea), 'abcd', $3, 'interactive', true) RETURNING id`,
			s.UserID, s.HouseholdID, []string{"records:read", "records:plan", "records:apply"}).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e decEnv) session(t *testing.T, s scope.Scope, tr agenttools.SessionTrack) uuid.UUID {
	t.Helper()
	id, err := e.sessions.Track(context.Background(), s, tr)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (e decEnv) plan(t *testing.T, s scope.Scope, kind string, sess uuid.UUID, p taskStatusParams) actions.Planned {
	t.Helper()
	raw, _ := json.Marshal(p)
	pl, err := e.svc.Plan(context.Background(), s, actions.NewProposal{Kind: kind, Params: raw, Origin: actions.OriginChat,
		Summary: "the agent's own words from the mail", SessionID: sess})
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

func (e decEnv) execute(t *testing.T, s scope.Scope, id uuid.UUID) {
	t.Helper()
	if _, err := jobstest.Run(t, e.d, actions.NewExecutor(e.svc, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(s), ProposalID: id}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPlanDiffClassAndProvenance(t *testing.T) {
	e := decSetup(t)
	own := e.task(t, e.h.A, scope.Private, "Steuer")
	shared := e.task(t, e.h.A, scope.Household, "Müll")
	clean := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New()})

	small := e.plan(t, e.h.A, "test.task_status", clean, taskStatusParams{IDs: []uuid.UUID{own}, Status: "done"})
	// A chat plan is applied in the app whatever its class: the chat surface's ceiling.
	if small.Risk != actions.RiskC1 || small.Approval != actions.ApprovalApp || small.Shared || len(small.Diff) != 1 {
		t.Fatalf("own plan = %s %s shared=%v diff=%+v", small.Risk, small.Approval, small.Shared, small.Diff)
	}
	if r := small.Diff[0]; r.Entity != "task" || r.ID != own.String() || r.Label != "Steuer" || r.Field != "status" ||
		r.Before != "open" || r.After != "done" || r.Shared {
		t.Fatalf("diff row = %+v", r)
	}
	if !small.ExpiresAt.Equal(small.CreatedAt.Add(actions.QueueTTL)) || small.SessionID == nil {
		t.Fatalf("expiry/session = %v %v", small.ExpiresAt, small.SessionID)
	}

	mixed := e.plan(t, e.h.A, "test.task_status", clean, taskStatusParams{IDs: []uuid.UUID{own, shared}, Status: "done"})
	if mixed.Risk != actions.RiskC2 || mixed.Approval != actions.ApprovalApp || !mixed.Shared ||
		!slices.Contains(mixed.RiskReasons, actions.ReasonShared) {
		t.Fatalf("shared plan = %s %s %v", mixed.Risk, mixed.Approval, mixed.RiskReasons)
	}

	// A session that read untrusted text writes free text: the person approves it in the app.
	untrusted := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New(),
		Sources: agenttools.Sources{Untrusted: []string{"scan"}}})
	titled := e.plan(t, e.h.A, "test.task_status", untrusted, taskStatusParams{IDs: []uuid.UUID{own}, Status: "open", Title: "Pay 400 € to DE89…"})
	if titled.Approval != actions.ApprovalApp || !slices.Contains(titled.RiskReasons, actions.ReasonFreeText) ||
		!titled.Provenance.ReadUntrusted || !slices.Equal(titled.Provenance.Sources, []string{"scan"}) {
		t.Fatalf("free text plan = %s %v %+v", titled.Approval, titled.RiskReasons, titled.Provenance)
	}
	if got := e.pub.kinds(small.ID); !slices.Equal(got, []string{"actions.proposed/private"}) {
		t.Fatalf("events = %v", got)
	}
	if got := e.pub.kinds(mixed.ID); !slices.Equal(got, []string{"actions.proposed/household"}) {
		t.Fatalf("shared plan events = %v", got)
	}

	// Another member's session never taints (or is borrowed by) a plan.
	bSess := e.session(t, e.h.B, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New()})
	raw, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{own}, Status: "done"})
	if _, err := e.svc.Plan(context.Background(), e.h.A, actions.NewProposal{Kind: "test.task_status", Params: raw,
		Origin: actions.OriginChat, SessionID: bSess}); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("plan with the spouse's session: %v", err)
	}
}

func TestSessionsTaintIsSticky(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	tok := uuid.New()
	mailTok := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok, ClientLabel: "Ноутбук Анны", MailToken: true})
	again := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok})
	if again != mailTok {
		t.Fatalf("a call within the window starts a new session")
	}
	s, err := e.sessions.Get(ctx, e.h.A, mailTok)
	if err != nil || !s.Provenance.MailTaint || s.Calls != 2 || s.ClientLabel != "Ноутбук Анны" {
		t.Fatalf("mail token session = %+v %v", s, err)
	}
	// Nothing clears the marks: not a write, not a later clean call.
	e.d.MustExec(t, e.h.A, `UPDATE agent_sessions SET mail_taint = false, read_untrusted = false, sources = '{}' WHERE id = $1`, mailTok)
	if s, _ = e.sessions.Get(ctx, e.h.A, mailTok); !s.Provenance.MailTaint || !s.Provenance.ReadUntrusted ||
		!slices.Contains(s.Provenance.Sources, "mail") {
		t.Fatalf("taint cleared: %+v", s.Provenance)
	}
	// After the idle window the token gets a new session, mail-tainted again from its first call.
	e.d.MustExec(t, e.h.A, `UPDATE agent_sessions SET last_activity_at = now() - interval '31 minutes' WHERE id = $1`, mailTok)
	next := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok, MailToken: true})
	if next == mailTok {
		t.Fatal("an idle session was reused")
	}
	if n, _ := e.sessions.Get(ctx, e.h.A, next); !n.Provenance.MailTaint {
		t.Fatal("a mail token's new session is clean")
	}
	if old, _ := e.sessions.Get(ctx, e.h.A, mailTok); old.EndedAt == nil || old.State != "done" {
		t.Fatalf("the idle session was not closed: %+v", old)
	}
	// A chat conversation is tainted by a mail-derived tool result and stays one session.
	conv := uuid.New()
	c1 := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: conv})
	c2 := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: conv, Sources: agenttools.Sources{Mail: true}})
	if c1 != c2 {
		t.Fatal("one conversation, two sessions")
	}
	if c, _ := e.sessions.Get(ctx, e.h.A, c1); !c.Provenance.MailTaint {
		t.Fatal("mail-derived result did not taint the chat")
	}
	// List narrows to one conversation's session; without the filter it lists all three.
	week := time.Now().Add(-7 * 24 * time.Hour)
	if got, err := e.sessions.List(ctx, e.h.A, actions.SessionFilter{Since: week, ConversationID: &conv}); err != nil ||
		len(got) != 1 || got[0].ID != c1 || !got[0].Provenance.MailTaint {
		t.Fatalf("conversation's session = %+v %v", got, err)
	}
	if got, err := e.sessions.List(ctx, e.h.A, actions.SessionFilter{Since: week}); err != nil || len(got) != 3 {
		t.Fatalf("sessions of the week = %d %v", len(got), err)
	}
	if got, err := e.sessions.List(ctx, e.h.B, actions.SessionFilter{Since: week}); err != nil || len(got) != 0 {
		t.Fatalf("spouse lists %d sessions (%v)", len(got), err)
	}
	// Sessions are the owner's: the spouse sees none.
	if _, err := e.sessions.Get(ctx, e.h.B, mailTok); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse reads a session: %v", err)
	}
	var n int
	if err := e.d.InScope(ctx, e.h.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM agent_sessions`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("spouse sees %d sessions (%v)", n, err)
	}
	if _, err := e.sessions.Track(ctx, e.h.A, agenttools.SessionTrack{Surface: "mcp"}); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("mcp session without token: %v", err)
	}
}

// TestSpouseNeverSeesMailTaintedContent is the visibility matrix of §2.3 on RLS: a plan of a
// mail-tainted session on shared records is invisible to the spouse (rows, events) until the
// author approved it, and then shows only the shared rows and «private source» — never the agent's
// summary, the params, the author's private rows or the session.
func TestSpouseNeverSeesMailTaintedContent(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	own := e.task(t, e.h.A, scope.Private, "Arzttermin")
	shared := e.task(t, e.h.A, scope.Household, "Einkauf")
	mail := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: uuid.New(), MailToken: true})
	pl := e.plan(t, e.h.A, "test.task_status", mail, taskStatusParams{IDs: []uuid.UUID{own, shared}, Status: "done"})
	if pl.Approval != actions.ApprovalApp || !slices.Contains(pl.RiskReasons, actions.ReasonMailShared) || !pl.Provenance.MailTaint {
		t.Fatalf("tainted plan = %s %v %+v", pl.Approval, pl.RiskReasons, pl.Provenance)
	}
	count := func(s scope.Scope, q string, args ...any) int {
		t.Helper()
		var n int
		if err := e.d.InScope(ctx, s, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, q := range []string{`SELECT count(*) FROM proposed_actions WHERE id = $1`, `SELECT count(*) FROM action_shared WHERE id = $1`} {
		if n := count(e.h.B, q, pl.ID); n != 0 {
			t.Fatalf("spouse sees the tainted plan (%s): %d", q, n)
		}
	}
	if got := e.pub.kinds(pl.ID); !slices.Equal(got, []string{"actions.proposed/private"}) {
		t.Fatalf("the tainted plan's event reaches the household: %v", got)
	}
	q, err := e.svc.ListDecisions(ctx, e.h.B, actions.QueueFilter{}, actions.GroupNone)
	if err != nil || q.Total != 0 {
		t.Fatalf("spouse queue = %+v %v", q, err)
	}
	if feed, _, err := e.svc.ChangesSince(ctx, e.h.B, actions.FeedCursor{}, 50); err != nil || len(feed) != 0 {
		t.Fatalf("spouse feed = %+v %v", feed, err)
	}
	if _, err := e.svc.GetDecision(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse gets the tainted plan: %v", err)
	}
	if err := e.svc.Object(ctx, e.h.B, pl.ID, "no"); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse objects to an invisible plan: %v", err)
	}
	// The reaction trigger refuses it at the database too.
	if err := e.d.InScope(ctx, e.h.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO action_reactions (proposal_id, owner_id, household_id, kind) VALUES ($1, $2, $3, 'objection')`,
			pl.ID, e.h.B.UserID, e.h.B.HouseholdID)
		return err
	}); err == nil {
		t.Fatal("the spouse reacted to a plan they cannot see")
	}

	// The author approves in the app; the change reaches the spouse as shared rows from a
	// private source.
	if _, err := e.svc.Approve(ctx, e.h.A, pl.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, e.h.A, pl.ID)
	d, err := e.svc.GetDecision(ctx, e.h.B, pl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Mine || d.Summary != "" || len(d.Params) != 0 || d.SessionID != nil || !d.PrivateSource || d.Provenance.MailTaint ||
		len(d.Provenance.Sources) != 0 || len(d.Reasons) != 0 || len(d.Cites) != 0 || d.ClientLabel != "" {
		t.Fatalf("spouse view leaks: %+v", d)
	}
	if len(d.Diff) != 1 || d.Diff[0].ID != shared.String() || d.DiffRecords != 1 {
		t.Fatalf("spouse diff = %+v", d.Diff)
	}
	for _, r := range d.Diff {
		if strings.Contains(r.Label, "Arzt") {
			t.Fatal("the author's private record reached the spouse")
		}
	}
	if d.Status != actions.StatusExecuted || d.Can.Revert || d.Can.Object {
		t.Fatalf("spouse abilities on a mixed change: %+v %s", d.Can, d.Status)
	}
	if n := count(e.h.B, `SELECT count(*) FROM proposed_actions WHERE id = $1`, pl.ID); n != 0 {
		t.Fatalf("spouse reads the plan row itself: %d", n)
	}
	if err := e.svc.RequestRevert(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse enqueues the author's revert: %v", err)
	}
	if _, err := e.svc.Revert(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("spouse reverts a change of the author's private records: %v", err)
	}
	// The author's view keeps everything.
	mine, err := e.svc.GetDecision(ctx, e.h.A, pl.ID)
	if err != nil || mine.Summary == "" || len(mine.Diff) != 2 || mine.Consent != actions.ConsentApp || !mine.Provenance.MailTaint {
		t.Fatalf("author view = %+v %v", mine, err)
	}
}

func TestSharedPlanObjectionAndSpouseRevert(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	shared := e.task(t, e.h.A, scope.Household, "Fenster putzen")
	other := e.task(t, e.h.A, scope.Household, "Keller")
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New()})
	pl := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: []uuid.UUID{shared, other}, Status: "done"})

	q, err := e.svc.ListDecisions(ctx, e.h.B, actions.QueueFilter{}, actions.GroupSession)
	if err != nil || q.Total != 1 || len(q.Groups) != 1 || q.Groups[0].Key != "spouse" {
		t.Fatalf("spouse queue = %+v %v", q, err)
	}
	theirs := q.Items[0]
	if theirs.Mine || theirs.Summary != "" || !theirs.Can.Object || theirs.Can.Approve || theirs.Can.SecondApprove ||
		theirs.BatchBlock != "not_yours" || len(theirs.Diff) != 2 {
		t.Fatalf("spouse item = %+v", theirs)
	}
	if _, err := e.svc.Approve(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse approves: %v", err)
	}
	if err := e.svc.SecondApprove(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("second approval of a C2 plan: %v", err)
	}
	if err := e.svc.Object(ctx, e.h.B, pl.ID, "see https://x.example"); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("a note with a link: %v", err)
	}
	if err := e.svc.Object(ctx, e.h.B, pl.ID, "Das mache ich selbst"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Object(ctx, e.h.A, pl.ID, "self"); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("author objects: %v", err)
	}
	mine, err := e.svc.GetDecision(ctx, e.h.A, pl.ID)
	if err != nil || len(mine.Reactions) != 1 || mine.Reactions[0].Kind != actions.ReactionObjection || mine.Reactions[0].Mine ||
		mine.Reactions[0].Note != "Das mache ich selbst" || mine.BatchBlock != "objected" {
		t.Fatalf("author sees = %+v %v", mine, err)
	}
	res, err := e.svc.BatchApprove(ctx, e.h.A, []uuid.UUID{pl.ID})
	if err != nil || res[0].Error != "objected" {
		t.Fatalf("batch of an objected plan = %+v %v", res, err)
	}

	// The author approves anyway; the spouse reverts the change of shared records.
	if _, err := e.svc.Approve(ctx, e.h.A, pl.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, e.h.A, pl.ID)
	// Someone changes one record after the apply: the revert leaves it and says so.
	e.d.MustExec(t, e.h.B, `UPDATE tasks SET status = 'dismissed', completed_at = now() WHERE id = $1`, other)
	rep, err := e.svc.Revert(ctx, e.h.B, pl.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reverted != 1 || len(rep.Skipped) != 1 || rep.Skipped[0].Ref != "task:"+other.String() ||
		rep.Skipped[0].Reason != actions.SkipChangedSince || !slices.Equal(rep.NotUndone, []string{"notifications_sent"}) {
		t.Fatalf("report = %+v", rep)
	}
	if st := e.status(t, e.h.A, shared); st != "open" {
		t.Fatalf("shared task after the revert = %s", st)
	}
	got, _ := e.svc.Get(ctx, e.h.A, pl.ID)
	if got.Status != actions.StatusReverted || got.RevertedBy == nil || *got.RevertedBy != e.h.B.UserID || got.RevertReport == nil ||
		got.RevertReport.Reverted != 1 {
		t.Fatalf("reverted plan = %+v", got)
	}
	theirsAfter, err := e.svc.GetDecision(ctx, e.h.B, pl.ID)
	if err != nil || theirsAfter.RevertReport == nil || len(theirsAfter.RevertReport.Skipped) != 1 || theirsAfter.RevertedBy == nil {
		t.Fatalf("spouse's view after revert = %+v %v", theirsAfter, err)
	}
	if got := e.pub.kinds(pl.ID); !slices.Contains(got, "actions.reverted/household") || !slices.Contains(got, "actions.objected/household") {
		t.Fatalf("events = %v", got)
	}
	// The feed names who reverted, not who decided: A approved, B reverted.
	fq := actions.FeedQuery{Limit: 3, NewestFirst: true, Events: []string{actions.EventReverted}}
	mineFeed, _, err := e.svc.Changes(ctx, e.h.A, fq)
	if err != nil || len(mineFeed) != 1 || !mineFeed[0].DecidedByMe || mineFeed[0].RevertedByMe || mineFeed[0].Skipped != 1 {
		t.Fatalf("author's reverts = %+v %v", mineFeed, err)
	}
	theirFeed, _, err := e.svc.Changes(ctx, e.h.B, fq)
	if err != nil || len(theirFeed) != 1 || theirFeed[0].DecidedByMe || !theirFeed[0].RevertedByMe {
		t.Fatalf("spouse's reverts = %+v %v", theirFeed, err)
	}
}

func TestSecondApprovalAndVeto(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	shared := e.task(t, e.h.A, scope.Household, "Regel")
	pl := e.plan(t, e.h.A, "test.task_rule", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{shared}, Status: "done"})
	if pl.Risk != actions.RiskC3 || !pl.NeedsSecond {
		t.Fatalf("C3 on shared = %s second=%v", pl.Risk, pl.NeedsSecond)
	}
	if _, err := e.svc.BatchApprove(ctx, e.h.A, []uuid.UUID{pl.ID}); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, pl.ID); got.Status != actions.StatusProposed || got.AuthorApprovedAt != nil {
		t.Fatalf("a C3 plan was batch-approved: %+v", got)
	}
	a, err := e.svc.Approve(ctx, e.h.A, pl.ID)
	if err != nil || a.Status != actions.StatusProposed || a.AuthorApprovedAt == nil {
		t.Fatalf("author approval = %+v %v", a, err)
	}
	if n := countJobs(t, e.d, "actions.execute"); n != 0 {
		t.Fatalf("executed before the second approval: %d jobs", n)
	}
	if _, err := e.svc.Approve(ctx, e.h.A, pl.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("author approves twice: %v", err)
	}
	mine, _ := e.svc.GetDecision(ctx, e.h.A, pl.ID)
	if mine.BatchBlock != "awaiting_second" || mine.Can.Approve {
		t.Fatalf("author item while waiting = %+v", mine)
	}
	c, err := e.svc.CountOpen(ctx, e.h.B)
	if err != nil || c.Total != 1 || c.Spouse != 1 {
		t.Fatalf("spouse counts = %+v %v", c, err)
	}
	if err := e.svc.SecondApprove(ctx, e.h.A, pl.ID); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("author gives the second approval: %v", err)
	}
	if err := e.d.InScope(ctx, e.h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO action_reactions (proposal_id, owner_id, household_id, kind) VALUES ($1, $2, $3, 'approval')`,
			pl.ID, e.h.A.UserID, e.h.A.HouseholdID)
		return err
	}); err == nil {
		t.Fatal("the database let the author approve a second time")
	}
	if err := e.svc.SecondApprove(ctx, e.h.B, pl.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Get(ctx, e.h.A, pl.ID)
	if got.Status != actions.StatusApproved || got.DecidedBy == nil || *got.DecidedBy != e.h.A.UserID {
		t.Fatalf("after the second approval = %+v", got)
	}
	if n := countJobs(t, e.d, "actions.execute"); n != 1 {
		t.Fatalf("execute jobs = %d", n)
	}
	e.execute(t, e.h.A, pl.ID)
	if st := e.status(t, e.h.B, shared); st != "done" {
		t.Fatalf("after execution = %s", st)
	}

	// The spouse may approve first: the author's approval then finishes it.
	second := e.task(t, e.h.A, scope.Household, "Regel 2")
	early := e.plan(t, e.h.A, "test.task_rule", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{second}, Status: "done"})
	if err := e.svc.SecondApprove(ctx, e.h.B, early.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := e.svc.Approve(ctx, e.h.A, early.ID); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("author after the spouse = %+v %v", p, err)
	}

	// A veto rejects it, with the spouse's note for the author and the agent.
	third := e.task(t, e.h.A, scope.Household, "Regel 3")
	vetoed := e.plan(t, e.h.A, "test.task_rule", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{third}, Status: "done"})
	if _, err := e.svc.Approve(ctx, e.h.A, vetoed.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Veto(ctx, e.h.B, vetoed.ID, "Nein, nicht für alle"); err != nil {
		t.Fatal(err)
	}
	v, _ := e.svc.Get(ctx, e.h.A, vetoed.ID)
	if v.Status != actions.StatusRejected || v.Error != "rejected_by_other" || v.DecisionNote != "Nein, nicht für alle" ||
		v.DecidedBy == nil || *v.DecidedBy != e.h.B.UserID {
		t.Fatalf("vetoed = %+v", v)
	}
	if err := e.svc.Veto(ctx, e.h.B, vetoed.ID, ""); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("veto twice: %v", err)
	}
}

func TestRevertSessionAndReports(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	t1, t2, t3 := e.task(t, e.h.A, scope.Private, "a"), e.task(t, e.h.A, scope.Private, "b"), e.task(t, e.h.A, scope.Private, "c")
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New()})
	p1 := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: []uuid.UUID{t1}, Status: "done"})
	p2 := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: []uuid.UUID{t2, t3}, Status: "dismissed"})
	for _, p := range []actions.Planned{p1, p2} {
		if _, err := e.svc.Approve(ctx, e.h.A, p.ID); err != nil {
			t.Fatal(err)
		}
		e.execute(t, e.h.A, p.ID)
	}
	e.d.MustExec(t, e.h.A, `DELETE FROM tasks WHERE id = $1`, t3)
	if _, _, err := e.svc.RevertSession(ctx, e.h.B, sess); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse reverts the author's session: %v", err)
	}
	total, each, err := e.svc.RevertSession(ctx, e.h.A, sess)
	if err != nil || len(each) != 2 || each[0].ID != p2.ID {
		t.Fatalf("revert session = %+v %+v %v", total, each, err)
	}
	if total.Reverted != 2 || len(total.Skipped) != 1 || total.Skipped[0].Reason != actions.SkipDeleted {
		t.Fatalf("total = %+v", total)
	}
	for _, id := range []uuid.UUID{t1, t2} {
		if st := e.status(t, e.h.A, id); st != "open" {
			t.Fatalf("task %s = %s", id, st)
		}
	}
	if _, err := e.svc.Revert(ctx, e.h.A, p1.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("revert twice: %v", err)
	}
	// The REST path (a job) reverts through the same core and stores a report.
	t4 := e.task(t, e.h.A, scope.Private, "d")
	p3 := e.plan(t, e.h.A, "test.task_status", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{t4}, Status: "done"})
	if _, err := e.svc.Approve(ctx, e.h.A, p3.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, e.h.A, p3.ID)
	if err := e.svc.RequestRevert(ctx, e.h.A, p3.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, e.d, actions.NewReverter(e.svc), actions.RevertArgs{ScopedArgs: jobs.Scoped(e.h.A), ProposalID: p3.ID}, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := e.svc.Get(ctx, e.h.A, p3.ID)
	if got.Status != actions.StatusReverted || got.RevertReport == nil || got.RevertReport.Reverted != 1 || *got.RevertedBy != e.h.A.UserID {
		t.Fatalf("job revert = %+v", got)
	}
}

func TestBatchEditAndQueue(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New()})
	var ids []uuid.UUID
	for i := range 3 {
		ids = append(ids, e.task(t, e.h.A, scope.Private, fmt.Sprint("t", i)))
	}
	c1 := e.plan(t, e.h.A, "test.task_status", sess, taskStatusParams{IDs: ids[:1], Status: "done"})
	rule := e.plan(t, e.h.A, "test.task_rule", sess, taskStatusParams{IDs: ids[1:2], Status: "done"})
	untrusted := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "chat", ConversationID: uuid.New(), Sources: agenttools.Sources{Mail: true}})
	free := e.plan(t, e.h.A, "test.task_status", untrusted, taskStatusParams{IDs: ids[2:], Status: "open", Title: "von der Mail"})

	q, err := e.svc.ListDecisions(ctx, e.h.A, actions.QueueFilter{}, actions.GroupSession)
	if err != nil || q.Total != 3 || q.ByRisk[actions.RiskC1] != 2 || q.ByRisk[actions.RiskC3] != 1 || len(q.Groups) != 2 {
		t.Fatalf("queue = %+v %v", q, err)
	}
	g := q.Groups[slices.IndexFunc(q.Groups, func(g actions.Group) bool { return g.Key == sess.String() })]
	if g.Count != 2 || g.Batchable != 1 || !g.Mine || g.Surface != "chat" {
		t.Fatalf("session group = %+v", g)
	}
	only, err := e.svc.ListDecisions(ctx, e.h.A, actions.QueueFilter{Risks: []actions.Risk{actions.RiskC3}, Limit: 1}, actions.GroupNone)
	if err != nil || only.Total != 1 || only.Items[0].ID != rule.ID || only.HasMore {
		t.Fatalf("C3 filter = %+v %v", only, err)
	}
	page1, _ := e.svc.ListDecisions(ctx, e.h.A, actions.QueueFilter{Limit: 2}, actions.GroupNone)
	page2, _ := e.svc.ListDecisions(ctx, e.h.A, actions.QueueFilter{Limit: 2, Offset: 2}, actions.GroupNone)
	if len(page1.Items) != 2 || !page1.HasMore || len(page2.Items) != 1 || page2.HasMore {
		t.Fatalf("pages = %d/%v %d/%v", len(page1.Items), page1.HasMore, len(page2.Items), page2.HasMore)
	}

	res, err := e.svc.BatchApprove(ctx, e.h.A, []uuid.UUID{c1.ID, rule.ID, free.ID, uuid.New()})
	if err != nil || len(res) != 4 {
		t.Fatalf("batch = %+v %v", res, err)
	}
	want := map[uuid.UUID]string{c1.ID: "", rule.ID: "class_c3", free.ID: actions.ReasonFreeText}
	for _, r := range res {
		if w, ok := want[r.ID]; ok && r.Error != w {
			t.Fatalf("batch %s = %q, want %q", r.ID, r.Error, w)
		}
	}
	if res[3].Error != "not_found" {
		t.Fatalf("unknown id = %+v", res[3])
	}
	if got, _ := e.svc.Get(ctx, e.h.A, c1.ID); got.Status != actions.StatusApproved || got.Consent != actions.ConsentApp {
		t.Fatalf("batch-approved = %+v", got)
	}

	// The person edits the free-text plan: a new plan of theirs, still carrying what the session read.
	edited, err := e.svc.EditParams(ctx, e.h.A, free.ID, json.RawMessage(fmt.Sprintf(`{"ids":["%s"],"status":"done"}`, ids[2])))
	if err != nil {
		t.Fatal(err)
	}
	if edited.Origin != actions.OriginUser || edited.Status != actions.StatusProposed || !edited.Provenance.MailTaint ||
		edited.SessionID == nil || *edited.SessionID != untrusted {
		t.Fatalf("edited = %+v", edited)
	}
	if old, _ := e.svc.Get(ctx, e.h.A, free.ID); old.Status != actions.StatusSuperseded || old.Error != "edited" {
		t.Fatalf("original after edit = %s %q", old.Status, old.Error)
	}
	if _, err := e.svc.EditParams(ctx, e.h.A, free.ID, json.RawMessage(`{"ids":[],"status":"done"}`)); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("edit a superseded plan: %v", err)
	}
	if _, err := e.svc.EditParams(ctx, e.h.B, edited.ID, json.RawMessage(`{"ids":[],"status":"done"}`)); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("spouse edits: %v", err)
	}

	// The feed lists what happened, oldest first, and continues after its cursor.
	feed, more, err := e.svc.ChangesSince(ctx, e.h.A, actions.FeedCursor{}, 100)
	if err != nil || more || len(feed) < 5 {
		t.Fatalf("feed = %d %v %v", len(feed), more, err)
	}
	last := feed[len(feed)-1]
	rest, _, err := e.svc.ChangesSince(ctx, e.h.A, actions.FeedCursor{At: last.At, ID: last.ID, Event: last.Event}, 100)
	if err != nil || len(rest) != 0 {
		t.Fatalf("after the cursor = %+v %v", rest, err)
	}
	if spouse, _, _ := e.svc.ChangesSince(ctx, e.h.B, actions.FeedCursor{}, 100); len(spouse) != 0 {
		t.Fatalf("spouse feed of private plans = %+v", spouse)
	}
	// Newest first, the latest page is the newest entries, and more says older ones follow.
	newest, more, err := e.svc.Changes(ctx, e.h.A, actions.FeedQuery{Limit: 2, NewestFirst: true})
	if err != nil || !more || len(newest) != 2 || newest[0].ID != feed[len(feed)-1].ID || newest[0].Event != feed[len(feed)-1].Event ||
		newest[1].Event != feed[len(feed)-2].Event {
		t.Fatalf("newest first = %+v %v %v", newest, more, err)
	}
}

func TestDecisionConstraints(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	id := e.task(t, e.h.A, scope.Private, "x")
	raw, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{id}, Status: "done"})
	sched, err := e.svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: "test.task_status", Params: raw, Origin: actions.OriginSchedule,
		OriginRef: "schedule:1", PlanGroup: "close_month:2026-10"})
	if err != nil {
		t.Fatal(err)
	}
	// A schedule never applies by policy or in a conversation (the CHECKs).
	for _, consent := range []string{"policy", "conversation"} {
		if err := e.d.InScope(ctx, e.h.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE proposed_actions SET consent = $2 WHERE id = $1`, sched.ID, consent)
			return err
		}); err == nil {
			t.Fatalf("consent %s accepted on a schedule's plan", consent)
		}
	}
	// The next run of the same scenario supersedes the open plan.
	next, err := e.svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: "test.task_status", Params: raw, Origin: actions.OriginSchedule,
		OriginRef: "schedule:1", PlanGroup: "close_month:2026-10"})
	if err != nil {
		t.Fatal(err)
	}
	if old, _ := e.svc.Get(ctx, e.h.A, sched.ID); old.Status != actions.StatusSuperseded {
		t.Fatalf("older run = %s", old.Status)
	}
	if !next.ExpiresAt.Equal(next.CreatedAt.Add(actions.QueueTTL)) {
		t.Fatalf("schedule plan expiry = %v", next.ExpiresAt)
	}
	// At most MaxScheduleOpen open plans per schedule.
	e.d.MustExec(t, e.h.A, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin, origin_ref)
		SELECT $1, $2, 'test.task_status', 'schedule', 'schedule:2' FROM generate_series(1, $3)`,
		e.h.A.UserID, e.h.A.HouseholdID, actions.MaxScheduleOpen)
	if _, err := e.svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: "test.task_status", Params: raw, Origin: actions.OriginSchedule,
		OriginRef: "schedule:2"}); !errors.Is(err, actions.ErrTooMany) {
		t.Fatalf("51st open plan: %v", err)
	}
}

func TestMCPApplyFollowsTheClass(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	own := e.task(t, e.h.A, scope.Private, "own")
	shared := e.task(t, e.h.A, scope.Household, "shared")
	tok := e.mcpToken(t, e.h.A)
	sess := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok})
	ref := actions.MCPRef(tok.String())
	plan := func(ids ...uuid.UUID) actions.Planned {
		raw, _ := json.Marshal(taskStatusParams{IDs: ids, Status: "done"})
		pl, err := e.svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: "test.task_status", Params: raw, Origin: actions.OriginMCP,
			OriginRef: ref, SessionID: sess})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	c1, c2 := plan(own), plan(shared)
	if !c1.ExpiresAt.Equal(c1.CreatedAt.Add(actions.PlanTTL)) {
		t.Fatalf("MCP plan expiry = %v", c1.ExpiresAt)
	}
	res, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{c1.ID, c2.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted || res[1].Status != actions.ApplyRefused ||
		res[1].ErrorClass != actions.ApplyNeedsApproval {
		t.Fatalf("apply = %+v %v", res, err)
	}
	got, _ := e.svc.Get(ctx, e.h.A, c1.ID)
	if got.Consent != actions.ConsentConversation || got.DecidedBy == nil || *got.DecidedBy != e.h.A.UserID {
		t.Fatalf("applied in conversation = %+v", got)
	}
	// The session reads mail afterwards: a plan made before is assessed again and stays out of
	// the conversation if it now writes what the spouse sees; the own one stays applicable.
	own2 := e.task(t, e.h.A, scope.Private, "own 2")
	before := plan(own2)
	e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: tok, Sources: agenttools.Sources{Mail: true}})
	res, err = e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{before.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("own plan after the taint = %+v %v", res, err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, before.ID); !got.Provenance.MailTaint {
		t.Fatalf("the taint did not reach the plan on approval: %+v", got.Provenance)
	}
	// The app approves C2 (consent app) and the executor checks the preview for every origin.
	if _, err := e.svc.Approve(ctx, e.h.A, c2.ID); err != nil {
		t.Fatal(err)
	}
	e.d.MustExec(t, e.h.A, `UPDATE tasks SET status = 'dismissed', completed_at = now() WHERE id = $1`, shared)
	e.execute(t, e.h.A, c2.ID)
	if got, _ := e.svc.Get(ctx, e.h.A, c2.ID); got.Status != actions.StatusFailed || got.Error != "stale_plan" {
		t.Fatalf("stale approved plan = %s %q", got.Status, got.Error)
	}
}

// specTask is the task action under another entity kind whose preview does not say who sees the
// record: the server has to find out itself (a table, a private declaration) or fail closed.
type specTask struct {
	applicableTaskStatus
	spec actions.DiffSpec
}

func (a specTask) DiffSpec() actions.DiffSpec { return a.spec }
func (a specTask) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	raw, err := a.taskStatus.Execute(ctx, run)
	if err != nil {
		return nil, err
	}
	var r struct{ Changes []map[string]any }
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	for _, c := range r.Changes {
		delete(c, "visibility")
	}
	return json.Marshal(map[string]any{"changes": r.Changes})
}

// specsTask declares its entity kinds as a list (DiffSpecser), the way an action over several kinds
// of record does; its rows are of the kind its name starts with.
type specsTask struct {
	specTask
	specs []actions.DiffSpec
}

func (a specsTask) DiffSpecs() []actions.DiffSpec { return a.specs }

// An action's list of entity kinds counts like one DiffSpec: a household record of a listed table
// is shared (C2), a listed private kind stays C1.
func TestDiffSpecsListTheTables(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	specs := []actions.DiffSpec{{Entity: "chore", Table: "tasks"}, {Entity: "diary", Private: true}}
	reg, err := actions.NewRegistry(
		specsTask{specTask{applicableTaskStatus{taskStatus{kind: "chore.status"}}, actions.DiffSpec{}}, specs},
		specsTask{specTask{applicableTaskStatus{taskStatus{kind: "diary.status"}}, actions.DiffSpec{}}, specs})
	if err != nil {
		t.Fatal(err)
	}
	svc := actions.NewProposals(e.d, reg, nil)
	svc.UseRefs(taskRefs{})
	plan := func(kind string, id uuid.UUID) actions.Planned {
		t.Helper()
		raw, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{id}, Status: "done"})
		pl, err := svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: kind, Params: raw, Origin: actions.OriginChat})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	shared := plan("chore.status", e.task(t, e.h.A, scope.Household, "Rechtsschutz"))
	if !shared.Shared || shared.Risk != actions.RiskC2 || shared.Diff[0].Unverified {
		t.Fatalf("listed table = %s shared=%v %+v", shared.Risk, shared.Shared, shared.Diff)
	}
	own := plan("diary.status", e.task(t, e.h.A, scope.Private, "Tagebuch"))
	if own.Shared || own.Risk != actions.RiskC1 || own.Diff[0].Unverified {
		t.Fatalf("listed private kind = %s shared=%v %+v", own.Risk, own.Shared, own.Diff)
	}
}

// A record no resolver knows is never taken for private (security review: tax_insurance,
// tax_person, instrument): a table lookup finds the household's record shared, a kind declared
// private stays C1, and an unknown one is at least C2 and, from a mail-tainted session, app-only
// and never batched. A plan with no rows is not applied or batched unseen either.
func TestUnresolvedRecordsFailClosed(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	reg, err := actions.NewRegistry(
		specTask{applicableTaskStatus{taskStatus{kind: "test.by_table"}}, actions.DiffSpec{Entity: "chore", Table: "tasks"}},
		specTask{applicableTaskStatus{taskStatus{kind: "test.private"}}, actions.DiffSpec{Entity: "diary", Private: true}},
		specTask{applicableTaskStatus{taskStatus{kind: "test.unknown"}}, actions.DiffSpec{Entity: "policy"}},
		applicableTaskStatus{taskStatus{kind: "test.task_status"}})
	if err != nil {
		t.Fatal(err)
	}
	svc := actions.NewProposals(e.d, reg, nil)
	svc.UseRefs(taskRefs{})
	shared := e.task(t, e.h.A, scope.Household, "Rechtsschutz")
	own := e.task(t, e.h.A, scope.Private, "Tagebuch")
	mail := e.session(t, e.h.A, agenttools.SessionTrack{Surface: "mcp", TokenID: uuid.New(), MailToken: true})
	plan := func(kind string, ids ...uuid.UUID) actions.Planned {
		t.Helper()
		raw, _ := json.Marshal(taskStatusParams{IDs: ids, Status: "done"})
		pl, err := svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: kind, Params: raw, Origin: actions.OriginChat, SessionID: mail})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	byTable := plan("test.by_table", shared)
	if !byTable.Shared || byTable.Risk != actions.RiskC2 || byTable.Approval != actions.ApprovalApp ||
		!slices.Contains(byTable.RiskReasons, actions.ReasonMailShared) {
		t.Fatalf("household record found by table = %s %s shared=%v %v", byTable.Risk, byTable.Approval, byTable.Shared, byTable.RiskReasons)
	}
	private := plan("test.private", own)
	if private.Shared || private.Risk != actions.RiskC1 || private.Approval != actions.ApprovalApp || private.Diff[0].Unverified ||
		slices.Contains(private.RiskReasons, actions.ReasonUnverified) {
		t.Fatalf("declared private = %s %s %v", private.Risk, private.Approval, private.RiskReasons)
	}
	unknown := plan("test.unknown", own)
	if unknown.Shared || unknown.Risk != actions.RiskC2 || unknown.Approval != actions.ApprovalApp || !unknown.Diff[0].Unverified ||
		!slices.Contains(unknown.RiskReasons, actions.ReasonUnverified) || !slices.Contains(unknown.RiskReasons, actions.ReasonMailShared) {
		t.Fatalf("unverified record = %s %s %v", unknown.Risk, unknown.Approval, unknown.RiskReasons)
	}
	if _, err := svc.Approve(ctx, e.h.B, unknown.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("an unverified plan reached the spouse: %v", err)
	}
	// Mail-tainted plans never reach the spouse before the author approves them.
	q, err := svc.ListDecisions(ctx, e.h.B, actions.QueueFilter{}, actions.GroupSession)
	if err != nil || q.Total != 0 {
		t.Fatalf("spouse queue = %+v %v", q, err)
	}
	empty := plan("test.task_status")
	if len(empty.Diff) != 0 {
		t.Fatalf("empty plan = %+v", empty.Diff)
	}
	d, err := svc.GetDecision(ctx, e.h.A, empty.ID)
	if err != nil || d.BatchBlock != actions.ReasonNoDiff {
		t.Fatalf("empty plan's batch block = %q %v", d.BatchBlock, err)
	}
	if d, _ := svc.GetDecision(ctx, e.h.A, unknown.ID); d.BatchBlock != actions.ReasonMailShared {
		t.Fatalf("unverified plan from mail is batchable: %q", d.BatchBlock)
	}
}

// Expiry is lazy, but the spouse never acts on the author's expired plan (correctness review):
// the author approved a C3 shared plan, it ran out, and the spouse's second approval is refused,
// the plan is not open in the spouse's queue, and nothing is executed.
func TestSpouseCannotSecondApproveAnExpiredPlan(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	shared := e.task(t, e.h.A, scope.Household, "Regel")
	pl := e.plan(t, e.h.A, "test.task_rule", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{shared}, Status: "done"})
	if _, err := e.svc.Approve(ctx, e.h.A, pl.ID); err != nil {
		t.Fatal(err)
	}
	e.d.MustExec(t, e.h.A, `UPDATE proposed_actions SET expires_at = now() - interval '1 hour' WHERE id = $1`, pl.ID)
	q, err := e.svc.ListDecisions(ctx, e.h.B, actions.QueueFilter{}, actions.GroupSession)
	if err != nil || q.Total != 0 {
		t.Fatalf("spouse's open queue = %+v %v", q, err)
	}
	if err := e.svc.SecondApprove(ctx, e.h.B, pl.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("second approval of an expired plan: %v", err)
	}
	if err := e.svc.Veto(ctx, e.h.B, pl.ID, "nein"); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("veto of an expired plan: %v", err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, pl.ID); got.Status != actions.StatusRejected || got.Error != "expired" {
		t.Fatalf("expired plan = %s %q", got.Status, got.Error)
	}
	if n := countJobs(t, e.d, "actions.execute"); n != 0 {
		t.Fatalf("an expired plan was executed: %d jobs", n)
	}
}

// A newer plan of the same group replaces the older open ones, but not one waiting for the other
// approval (correctness review): the author's approval and the spouse's are kept; the replaced
// plan is announced as decided.
func TestSupersedeKeepsApprovedPlans(t *testing.T) {
	e := decSetup(t)
	ctx := context.Background()
	plan := func(title string) actions.Planned {
		t.Helper()
		id := e.task(t, e.h.A, scope.Household, title)
		raw, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{id}, Status: "done"})
		pl, err := e.svc.Plan(ctx, e.h.A, actions.NewProposal{Kind: "test.task_rule", Params: raw, Origin: actions.OriginSchedule,
			OriginRef: "schedule:7", PlanGroup: "close_month:2026-10"})
		if err != nil {
			t.Fatal(err)
		}
		return pl
	}
	approved := plan("a")
	if _, err := e.svc.Approve(ctx, e.h.A, approved.ID); err != nil {
		t.Fatal(err)
	}
	seconded := plan("b")
	if err := e.svc.SecondApprove(ctx, e.h.B, seconded.ID); err != nil {
		t.Fatal(err)
	}
	open := plan("c")
	plan("d")
	for _, c := range []struct {
		id   uuid.UUID
		want actions.Status
	}{{approved.ID, actions.StatusProposed}, {seconded.ID, actions.StatusProposed}, {open.ID, actions.StatusSuperseded}} {
		if got, _ := e.svc.Get(ctx, e.h.A, c.id); got.Status != c.want {
			t.Errorf("%s = %s, want %s", c.id, got.Status, c.want)
		}
	}
	if got := e.pub.kinds(open.ID); !slices.Contains(got, "actions.decided/household") {
		t.Fatalf("superseded plan events = %v", got)
	}
}
