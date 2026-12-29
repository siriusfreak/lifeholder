package mcp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A token's call limit answers the tool call with rate_limited and a retry-after, journaled
// like any refusal; the member's limit holds across the member's tokens.
func TestEndpointCallLimits(t *testing.T) {
	e := newEnv(t, Limits{PerMinute: 1, Burst: 2, MemberPerMinute: 1, MemberBurst: 3})
	calls := &fakeCalls{}
	e.srv.Close()
	e.srv = httptest.NewServer(NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{PerMinute: 1, Burst: 2, MemberPerMinute: 1,
		MemberBurst: 3}, "test", discard).WithOps(testOps(t)).WithCallLog(calls))
	t.Cleanup(e.srv.Close)
	second := e.a
	second.TokenID = uuid.New()
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_a2"] = second
	e.auth.mu.Unlock()
	s, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if out, isErr := call(t, s, "whoami", map[string]any{}); isErr {
			t.Fatalf("call %d: %s", i, out)
		}
	}
	out, isErr := call(t, s, "whoami", map[string]any{})
	var te agenttools.ToolError
	if err := json.Unmarshal([]byte(out), &te); err != nil || !isErr || te.Code != "rate_limited" ||
		te.RetryAfter < 1 || !te.Retryable || !strings.Contains(te.Hint, "retry after") || !strings.Contains(te.Message, "this token") {
		t.Fatalf("over the token's limit: %v %s", isErr, out)
	}
	if !strings.Contains(out, `"retry_after_seconds":`) {
		t.Fatalf("no retry_after_seconds: %s", out)
	}
	// The second token of the same member has its own bucket, but the member's (burst 3) is
	// spent after one more call.
	s2, err := e.connect(t, "lhmcp_a2")
	if err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(t, s2, "whoami", map[string]any{}); isErr {
		t.Fatalf("second token: %s", out)
	}
	if out, isErr := call(t, s2, "whoami", map[string]any{}); !isErr || !strings.Contains(out, "this person") {
		t.Fatalf("member's limit: %v %s", isErr, out)
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	var refused int
	for _, c := range calls.got {
		if c.ErrorCode == agenttools.CodeRateLimited {
			refused++
		}
	}
	if refused != 2 || len(calls.got) != 5 {
		t.Fatalf("journal: %d refused of %+v", refused, calls.got)
	}
}

// A token's masking hides what its owner chose in every tool result before it leaves (identifiers,
// the other members' names), counts it in the journal, and a token without masking is served as
// before.
func TestEndpointMasksResults(t *testing.T) {
	e := newEnv(t, Limits{})
	calls := &fakeCalls{}
	e.srv.Close()
	echo, err := agenttools.NewFunc("echo", "Echoes a note.",
		func(_ context.Context, s scope.Scope, in noteIn) (map[string]any, error) {
			return map[string]any{"user": s.UserID.String(), "notes": in.Text}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := agenttools.NewRegistry(echo)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(NewEndpoint(e.auth, reg, testPolicy, Limits{}, "test", discard).
		WithCallLog(calls).WithMemberNames(func(context.Context, scope.Scope) ([]string, error) { return []string{"Boris Muster"}, nil }))
	t.Cleanup(e.srv.Close)
	masked := e.a
	masked.TokenID, masked.Mask = uuid.New(), []string{"iban", "member_name"}
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_m"] = masked
	e.auth.mu.Unlock()
	args := map[string]any{"text": "DE89 3704 0044 0532 0130 00, boris paid"}
	plain, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := call(t, plain, "echo", args); !strings.Contains(out, "DE89 3704") || !strings.Contains(out, "boris paid") {
		t.Fatalf("unmasked token: %s", out)
	}
	s, err := e.connect(t, "lhmcp_m")
	if err != nil {
		t.Fatal(err)
	}
	out, isErr := call(t, s, "echo", args)
	if isErr || strings.Contains(out, "3704") || !strings.Contains(out, "[IBAN_DE_1]") || !strings.Contains(out, "‹member› paid") ||
		!strings.Contains(out, masked.Scope.UserID.String()) {
		t.Fatalf("masked token: %v %s", isErr, out)
	}
	calls.mu.Lock()
	defer calls.mu.Unlock()
	last := calls.got[len(calls.got)-1]
	if last.Masked["iban"] != 1 || last.Masked["member_name"] != 1 {
		t.Fatalf("journal masked = %v", last.Masked)
	}
}

// A tool error is an answer too: its message and hint quote record content (a sentinel wrapping
// an IBAN, a name, an amount), so the token's masking applies to them as to a result.
func TestEndpointMasksErrors(t *testing.T) {
	e := newEnv(t, Limits{})
	e.srv.Close()
	fail, err := agenttools.NewFunc("fail", "Fails with record content.",
		func(_ context.Context, _ scope.Scope, in noteIn) (map[string]any, error) {
			return nil, &agenttools.ToolError{Code: agenttools.CodeConflict, Message: "cannot match " + in.Text,
				Hint: "ask Boris Muster about DE89 3704 0044 0532 0130 00"}
		})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := agenttools.NewRegistry(fail)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(NewEndpoint(e.auth, reg, testPolicy, Limits{}, "test", discard).
		WithMemberNames(func(context.Context, scope.Scope) ([]string, error) { return []string{"Boris Muster"}, nil }))
	t.Cleanup(e.srv.Close)
	masked := e.a
	masked.TokenID, masked.Mask = uuid.New(), []string{"iban", "member_name"}
	e.auth.mu.Lock()
	e.auth.tokens["lhmcp_m"] = masked
	e.auth.mu.Unlock()
	args := map[string]any{"text": "DE89 3704 0044 0532 0130 00 from Boris"}
	plain, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(t, plain, "fail", args); !isErr || !strings.Contains(out, "3704") {
		t.Fatalf("unmasked token: %v %s", isErr, out)
	}
	s, err := e.connect(t, "lhmcp_m")
	if err != nil {
		t.Fatal(err)
	}
	out, isErr := call(t, s, "fail", args)
	if !isErr || strings.Contains(out, "3704") || strings.Contains(out, "Boris") || !strings.Contains(out, "[IBAN_DE_1]") ||
		!strings.Contains(out, "‹member›") || !strings.Contains(out, `"code":"conflict"`) {
		t.Fatalf("masked token: %v %s", isErr, out)
	}
}
