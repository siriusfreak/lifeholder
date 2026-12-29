package mcp

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeCalls keeps the journaled calls.
type fakeCalls struct {
	mu  sync.Mutex
	got []agenttools.Call
}

func (f *fakeCalls) RecordCall(_ context.Context, _ scope.Scope, c agenttools.Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, c)
}

// Scopes, not the old flags, decide what a token is served: a plan-only token plans and lists but
// never applies, gets the plan-only instructions and has apply_changes marked unavailable in fix
// hints; an autonomous token with every scope is told its plans wait for the app.
func TestEndpointServesByScope(t *testing.T) {
	e := newEnv(t, Limits{})
	planOnly := Principal{Scope: e.a.Scope, TokenID: uuid.New(), AllowWrite: true,
		Scopes: []string{agenttools.ScopeRecordsRead, agenttools.ScopeRecordsPlan}, Mode: agenttools.ModeInteractive}
	auto := Principal{Scope: e.a.Scope, TokenID: uuid.New(), AllowWrite: true,
		Scopes: fromFlags(false, true), Mode: agenttools.ModeAutonomous}
	readOnly := Principal{Scope: e.a.Scope, TokenID: uuid.New(), Scopes: []string{agenttools.ScopeRecordsRead},
		Mode: agenttools.ModeInteractive}
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_plan"], e.auth.tokens["lhmcp_auto"], e.auth.tokens["lhmcp_ro"] = planOnly, auto, readOnly
	e.auth.mu.Unlock()
	for token, want := range map[string][]string{
		"lhmcp_plan": {"broken", "list_changes", "plan_note", "propose_note", "whoami"},
		"lhmcp_auto": {"apply_changes", "broken", "list_changes", "plan_note", "propose_note", "whoami"},
		"lhmcp_ro":   {"broken", "propose_note", "whoami"},
	} {
		s, err := e.connect(t, token)
		if err != nil {
			t.Fatal(err)
		}
		tools := toolNames(t, s)
		got := make([]string, 0, len(tools))
		for n := range tools {
			got = append(got, n)
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s lists %v, want %v", token, got, want)
		}
		ins := s.InitializeResult().Instructions
		switch token {
		case "lhmcp_ro":
			if ins != instructions+readOnlyInstructions {
				t.Errorf("%s: instructions %q", token, ins)
			}
		default:
			if ins != instructions+planOnlyInstructions || strings.Contains(ins, "then apply with apply_changes") {
				t.Errorf("%s: instructions %q", token, ins)
			}
		}
	}
	ep := NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard).WithOps(testOps(t))
	if names := ep.unavailableNames(planOnly); !names["apply_changes"] || names["plan_note"] || names["list_changes"] {
		t.Fatalf("unavailable for plan-only = %v", names)
	}
}

// Every MCP call goes into the journal: the token and its name, the session, the tool's class, the
// arguments as the client sent them (the journal summarises), how it ended and the plans it made or
// acted on; a refusal by the envelope's code.
func TestEndpointJournalsCalls(t *testing.T) {
	e, c, _ := writeEnv(t, Limits{})
	calls := &fakeCalls{}
	sess := &fakeSessions{id: uuid.New()}
	e.srv.Close()
	e.srv = httptest.NewServer(NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard).
		WithOps(testOps(t)).WithCallLog(calls).WithSessions(sess))
	t.Cleanup(e.srv.Close)
	c.Label = "Ноутбук Анны"
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_c"] = c
	e.auth.mu.Unlock()
	s, err := e.connect(t, "lhmcp_c")
	if err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(t, s, "plan_note", map[string]any{"text": "milk"}); isErr {
		t.Fatalf("plan_note = %s", out)
	}
	pid := uuid.New()
	call(t, s, "apply_changes", map[string]any{"proposal_ids": []string{pid.String()}})
	if _, isErr := call(t, s, "broken", map[string]any{}); !isErr {
		t.Fatal("broken did not fail")
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	if len(calls.got) != 3 {
		t.Fatalf("journal = %+v", calls.got)
	}
	plan, apply, broken := calls.got[0], calls.got[1], calls.got[2]
	if plan.Tool != "plan_note" || plan.Surface != agenttools.SurfaceMCP || plan.TokenID != c.TokenID || plan.ClientLabel != "Ноутбук Анны" ||
		plan.Session != sess.id || plan.Risk != "P" || plan.ErrorCode != "" || plan.Args["text"] != "milk" || len(agenttools.ResultPlanIDs(plan.Result)) != 1 {
		t.Fatalf("plan call = %+v", plan)
	}
	if apply.Tool != "apply_changes" || apply.Risk != "C1" || len(apply.ProposalIDs) != 1 || apply.ProposalIDs[0] != pid {
		t.Fatalf("apply call = %+v", apply)
	}
	if broken.ErrorCode == "" || broken.Result != nil {
		t.Fatalf("broken call = %+v", broken)
	}
}

func TestTokenScopesFollowTheFlags(t *testing.T) {
	if got := fromFlags(true, true); !slices.Equal(got, Scopes) {
		t.Fatalf("all flags = %v", got)
	}
	if got, err := checkScopes([]string{"records:apply"}); err == nil {
		t.Fatalf("apply without plan = %v", got)
	}
	if _, err := checkScopes([]string{"admin"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown scope = %v", err)
	}
	got, err := accessScopes(Access{Scopes: []string{"jobs:run", "mail:read:self", "jobs:run"}})
	if err != nil || !slices.Equal(got, []string{"records:read", "jobs:run"}) {
		t.Fatalf("mail only through Mail: %v %v", got, err)
	}
	cur := Token{Scopes: fromFlags(true, false), AllowMail: true}
	got, err = patchScopes(cur, Patch{Scopes: &[]string{"records:plan"}})
	if err != nil || !slices.Equal(got, []string{"records:read", "records:plan", "mail:read:self"}) {
		t.Fatalf("patch keeps mail: %v %v", got, err)
	}
	if m, w := flags(got); !m || !w {
		t.Fatalf("flags = %v %v", m, w)
	}
	off := false
	got, _ = patchScopes(Token{Scopes: fromFlags(false, true)}, Patch{AllowWrite: &off})
	if !slices.Equal(got, []string{"records:read"}) {
		t.Fatalf("allow_write off = %v", got)
	}
}
