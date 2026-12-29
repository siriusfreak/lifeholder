package actions_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// linkAction creates an evidence link in the owner's scope; Revert deletes it. It counts calls so
// tests can check idempotency.
type linkAction struct {
	executes atomic.Int32
	fail     error
}

func (*linkAction) Kind() string                  { return "test.link" }
func (*linkAction) ParamsSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }

func (a *linkAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	a.executes.Add(1)
	if a.fail != nil {
		return nil, a.fail
	}
	var id uuid.UUID
	if err := run.Tx.QueryRow(ctx, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id)
		VALUES ($1, $2, 'proposal', $3, 'document', gen_random_uuid()) RETURNING id`,
		run.Scope.UserID, run.Scope.HouseholdID, run.ProposalID).Scan(&id); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"link_id": id.String()})
}

func (a *linkAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r struct {
		LinkID uuid.UUID `json:"link_id"`
	}
	if err := json.Unmarshal(result, &r); err != nil {
		return err
	}
	_, err := run.Tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1`, r.LinkID)
	return err
}

func TestRegistry(t *testing.T) {
	r, err := actions.NewRegistry(&linkAction{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("test.link"); !ok || len(r.Kinds()) != 1 {
		t.Fatal("Get")
	}
	if _, err := actions.NewRegistry(&linkAction{}, &linkAction{}); err == nil {
		t.Fatal("duplicate accepted")
	}
	if _, err := actions.NewRegistry(&badKind{}); err == nil {
		t.Fatal("bad kind accepted")
	}
}

type badKind struct{ linkAction }

func (*badKind) Kind() string { return "Bad" }

func setup(t *testing.T) (*dbtest.DB, dbtest.Household, *actions.Proposals, *linkAction, *actions.Registry) {
	t.Helper()
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	act := &linkAction{}
	reg, err := actions.NewRegistry(act)
	if err != nil {
		t.Fatal(err)
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return d, h, actions.NewProposals(d, reg, client), act, reg
}

func countJobs(t *testing.T, d *dbtest.DB, kind string) int {
	t.Helper()
	var n int
	if err := d.AsSystem(context.Background(), "test", func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM river_job WHERE kind = $1`, kind).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLifecycle(t *testing.T) {
	d, h, svc, act, _ := setup(t)
	ctx := context.Background()

	p, err := svc.Propose(ctx, h.A, actions.NewProposal{Kind: "test.link", Origin: actions.OriginAgent, OriginRef: "chat-1"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != actions.StatusProposed || p.OwnerID != h.A.UserID || p.Visibility != scope.Private || p.OriginRef != "chat-1" {
		t.Fatalf("proposal = %+v", p)
	}
	if list, _ := svc.List(ctx, h.B, actions.ListFilter{}); len(list) != 0 {
		t.Fatalf("B sees A's private proposal: %v", list)
	}
	if _, err := svc.Approve(ctx, h.B, p.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("B approves A's proposal: %v", err)
	}

	approved, err := svc.Approve(ctx, h.A, p.ID)
	if err != nil || approved.Status != actions.StatusApproved || approved.DecidedAt == nil {
		t.Fatalf("approve: %+v %v", approved, err)
	}
	if _, err := svc.Approve(ctx, h.A, p.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("second approve: %v", err)
	}
	if n := countJobs(t, d, "actions.execute"); n != 1 {
		t.Fatalf("execute jobs = %d", n)
	}

	exec := actions.NewExecutor(svc, discard)
	args := actions.ExecuteArgs{ScopedArgs: jobs.Scoped(h.A), ProposalID: p.ID}
	for range 2 { // second run is a retry after commit: must not execute again
		if _, err := jobstest.Run(t, d, exec, args, nil); err != nil {
			t.Fatal(err)
		}
	}
	if act.executes.Load() != 1 {
		t.Fatalf("Execute called %d times", act.executes.Load())
	}
	got, err := svc.Get(ctx, h.A, p.ID)
	if err != nil || got.Status != actions.StatusExecuted || got.ExecutedAt == nil || !strings.Contains(string(got.Result), "link_id") {
		t.Fatalf("after execute: %+v %v", got, err)
	}

	if err := svc.RequestRevert(ctx, h.B, p.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("B reverts: %v", err)
	}
	if err := svc.RequestRevert(ctx, h.A, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, d, actions.NewReverter(svc), actions.RevertArgs{ScopedArgs: jobs.Scoped(h.A), ProposalID: p.ID}, nil); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx, h.A, p.ID)
	var links int
	_ = d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_id = $1`, p.ID).Scan(&links)
	})
	if got.Status != actions.StatusReverted || links != 0 {
		t.Fatalf("after revert: status=%s links=%d", got.Status, links)
	}
	if err := svc.RequestRevert(ctx, h.A, p.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("revert twice: %v", err)
	}
}

func TestRejectAndValidation(t *testing.T) {
	_, h, svc, _, _ := setup(t)
	ctx := context.Background()
	p, err := svc.Propose(ctx, h.A, actions.NewProposal{Kind: "test.link", Origin: actions.OriginRule, Visibility: scope.Household,
		Params: json.RawMessage(`{"label":"lh/receipt"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := svc.List(ctx, h.B, actions.ListFilter{Status: actions.StatusProposed}); len(list) != 1 {
		t.Fatalf("B should see the household proposal, got %d", len(list))
	}
	if _, err := svc.Reject(ctx, h.B, p.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("B rejects A's household proposal: %v", err)
	}
	r, err := svc.Reject(ctx, h.A, p.ID)
	if err != nil || r.Status != actions.StatusRejected {
		t.Fatalf("reject: %+v %v", r, err)
	}
	if _, err := svc.Approve(ctx, h.A, p.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("approve after reject: %v", err)
	}

	tests := []struct {
		name string
		in   actions.NewProposal
		want error
	}{
		{"unknown kind", actions.NewProposal{Kind: "gmail.send", Origin: actions.OriginAgent}, actions.ErrUnknownKind},
		{"bad origin", actions.NewProposal{Kind: "test.link", Origin: "webhook"}, actions.ErrInvalid},
		{"params not object", actions.NewProposal{Kind: "test.link", Origin: actions.OriginChat, Params: json.RawMessage(`[1]`)}, actions.ErrInvalid},
		{"bad visibility", actions.NewProposal{Kind: "test.link", Origin: actions.OriginChat, Visibility: "public"}, actions.ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Propose(ctx, h.A, tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := svc.Get(ctx, h.A, uuid.New()); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("Get unknown: %v", err)
	}
}

func TestExecuteFailureIsRecordedRedacted(t *testing.T) {
	d, h, svc, act, _ := setup(t)
	ctx := context.Background()
	act.fail = errors.New("gmail said: message from anna@example.test not found")
	p, _ := svc.Propose(ctx, h.A, actions.NewProposal{Kind: "test.link", Origin: actions.OriginChat})
	if _, err := svc.Approve(ctx, h.A, p.ID); err != nil {
		t.Fatal(err)
	}
	_, err := jobstest.Run(t, d, actions.NewExecutor(svc, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(h.A), ProposalID: p.ID}, &river.InsertOpts{MaxAttempts: 1})
	if err == nil {
		t.Fatal("expected failure")
	}
	got, _ := svc.Get(ctx, h.A, p.ID)
	if got.Status != actions.StatusFailed || got.Error == "" || strings.Contains(got.Error, "anna") {
		t.Fatalf("failed proposal = status %s error %q", got.Status, got.Error)
	}
}

// schemaAction has a real params schema; only Kind and ParamsSchema matter for validation.
type schemaAction struct {
	linkAction
	kind, schema string
}

func (a *schemaAction) Kind() string                  { return a.kind }
func (a *schemaAction) ParamsSchema() json.RawMessage { return json.RawMessage(a.schema) }

func TestValidateParams(t *testing.T) {
	reg, err := actions.NewRegistry(&schemaAction{kind: "doc.tag", schema: `{"type":"object","additionalProperties":false,
		"required":["document_id","tag"],"properties":{"document_id":{"type":"string","format":"uuid"},"tag":{"type":"string","minLength":1}}}`})
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, kind, params string
		want               error
	}{
		{"valid", "doc.tag", `{"document_id":"6f1c1f1e-1111-4a4a-9a9a-000000000001","tag":"tax"}`, nil},
		{"missing field", "doc.tag", `{"tag":"tax"}`, actions.ErrInvalid},
		{"extra field", "doc.tag", `{"document_id":"x","tag":"tax","delete":true}`, actions.ErrInvalid},
		{"wrong type", "doc.tag", `{"document_id":"x","tag":7}`, actions.ErrInvalid},
		{"not an object", "doc.tag", `[]`, actions.ErrInvalid},
		{"not json", "doc.tag", `{`, actions.ErrInvalid},
		{"unknown kind", "doc.nope", `{}`, actions.ErrUnknownKind},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := reg.ValidateParams(tc.kind, json.RawMessage(tc.params))
			if (tc.want == nil) != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := actions.NewRegistry(&schemaAction{kind: "doc.bad", schema: `{"type":7}`}); err == nil {
		t.Error("broken params schema accepted")
	}
	if _, err := actions.NewRegistry(&schemaAction{kind: "doc.empty"}); err == nil {
		t.Error("missing params schema accepted")
	}
}
