package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectinprocess"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// connect.NewServer runs its first interceptor outermost; doc.go's order rests on that.
func TestInterceptorOrderFirstIsOutermost(t *testing.T) {
	var order []string
	mark := func(name string) connect.ServerInterceptor {
		return func(next connect.ServerFunc) connect.ServerFunc {
			return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
				order = append(order, name+">")
				err := next(ctx, spec, stream)
				order = append(order, "<"+name)
				return err
			}
		}
	}
	srv := connect.NewServer(mark("a"), mark("b"))
	srv.Register(unary(echoSpec, newMoney, echo(&seen{}, nil)))
	if _, err := call(t.Context(), connect.NewClient(connectinprocess.New(srv)), echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a>", "b>", "<b", "<a"}; !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		code       connect.Code
		reason     string
		message    string
		violations []string
		level      slog.Level
		logged     bool
	}{
		{name: "app error", err: apperr.NotFound.WithMessage("no such task").WithParams(map[string]string{"id": "1"}),
			code: connect.CodeNotFound, reason: "not_found", message: "no such task"},
		{name: "app error wrapped", err: fmt.Errorf("tasks: %w", apperr.Conflict), code: connect.CodeAlreadyExists, reason: "conflict", message: "conflict"},
		{name: "app error server fault", err: apperr.New(commonv1.AppError_APP_ERROR_INTERNAL, ""), code: connect.CodeInternal,
			reason: "internal", message: "internal", level: slog.LevelError, logged: true},
		{name: "unknown app code", err: apperr.New(commonv1.AppError(99999), "x"), code: connect.CodeInternal, reason: "internal",
			message: "internal error", level: slog.LevelError, logged: true},
		{name: "extension error answers with its reason's code", err: fmt.Errorf("letters: %w",
			apperr.Extension(apperr.Reason{Unit: "x", Code: "y", RPC: connect.CodeFailedPrecondition}, "no letter yet")),
			code: connect.CodeFailedPrecondition, reason: "x.y", message: "no letter yet"},
		{name: "extension error without a message names its reason", err: apperr.Extension(apperr.Reason{Unit: "x", Code: "y",
			RPC: connect.CodeNotFound}, ""), code: connect.CodeNotFound, reason: "x.y", message: "x.y"},
		{name: "extension error without a valid reason is internal", err: apperr.Extension(apperr.Reason{Unit: "X", Code: "y",
			RPC: connect.CodeFailedPrecondition}, "x"), code: connect.CodeInternal, reason: "internal", message: "internal error",
			level: slog.LevelError, logged: true},
		{name: "field errors joined", err: errors.Join(apperr.Field("price.amount", "string.pattern", "bad amount"),
			fmt.Errorf("due: %w", apperr.Field("due", "lifeholder.iso_date", "bad day"))),
			code: connect.CodeInvalidArgument, reason: "invalid_argument",
			violations: []string{"due:lifeholder.iso_date", "price.amount:string.pattern"}},
		{name: "app error with fields keeps its code", err: apperr.Invalid.WithFields(&apperr.FieldError{Field: "steps.0.params", RuleID: "invalid_rule", Message: "unknown param"}),
			code: connect.CodeInvalidArgument, reason: "invalid", message: "invalid request", violations: []string{"steps.0.params:invalid_rule"}},
		{name: "plain error is internal and hidden", err: errors.New("pgx: relation lh_secret"), code: connect.CodeInternal,
			reason: "internal", message: "internal error", level: slog.LevelError, logged: true},
		{name: "client gone", err: fmt.Errorf("query: %w", context.Canceled), code: connect.CodeCanceled, message: "canceled",
			level: slog.LevelInfo, logged: true},
		{name: "deadline", err: fmt.Errorf("query: %w", context.DeadlineExceeded), code: connect.CodeDeadlineExceeded,
			message: "deadline exceeded", level: slog.LevelWarn, logged: true},
		{name: "connect error passes", err: connect.NewError(connect.CodeFailedPrecondition, "plan changed"),
			code: connect.CodeFailedPrecondition, message: "plan changed"},
		{name: "connect canceled passes quietly", err: connect.NewError(connect.CodeCanceled, "gone"), code: connect.CodeCanceled,
			message: "canceled", level: slog.LevelInfo, logged: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logs := &logSink{}
			srv := connect.NewServer(rpc.Errors(slog.New(logs)))
			srv.Register(unary(echoSpec, newMoney, func(context.Context, *commonv1.Money) (*commonv1.Money, error) { return nil, tc.err }))
			_, err := call(t.Context(), connect.NewClient(connectinprocess.New(srv)), echoSpec, &commonv1.Money{})
			if got := connect.CodeOf(err); got != tc.code {
				t.Fatalf("code = %v, want %v (%v)", got, tc.code, err)
			}
			ce, _ := errors.AsType[*connect.Error](err)
			if tc.message != "" && ce.Message() != tc.message {
				t.Errorf("message = %q, want %q", ce.Message(), tc.message)
			}
			if d := detailOf(t, err); d.GetReason() != tc.reason {
				t.Errorf("detail reason = %q, want %q", d.GetReason(), tc.reason)
			}
			if got := violationsOf(err); !slices.Equal(got, tc.violations) {
				t.Errorf("violations = %v, want %v", got, tc.violations)
			}
			levels := logs.levels()
			if tc.logged != (len(levels) > 0) || (tc.logged && levels[0] != tc.level) {
				t.Errorf("logs = %s, want logged=%v at %v", logs.text(), tc.logged, tc.level)
			}
			if slices.Contains(levels, slog.LevelError) && tc.level != slog.LevelError {
				t.Errorf("logged at ERROR: %s", logs.text())
			}
		})
	}
}

func TestErrorParamsReachDetail(t *testing.T) {
	srv := connect.NewServer(rpc.Errors(slog.New(slog.DiscardHandler)))
	srv.Register(unary(echoSpec, newMoney, func(context.Context, *commonv1.Money) (*commonv1.Money, error) {
		return nil, apperr.New(commonv1.AppError_APP_ERROR_RATE_LIMITED, "slow down").WithParams(map[string]string{"retry_after": "30"}).WithHint("wait")
	}))
	_, err := call(t.Context(), connect.NewClient(connectinprocess.New(srv)), echoSpec, &commonv1.Money{})
	d := detailOf(t, err)
	if connect.CodeOf(err) != connect.CodeResourceExhausted || d.GetParams()["retry_after"] != "30" || d.GetHint() != "wait" || !d.GetRetryable() {
		t.Fatalf("err = %v, detail = %v", err, d)
	}
}

func TestAuth(t *testing.T) {
	denied := errors.New("method says no")
	srv := connect.NewServer(rpc.Auth(func(_ context.Context, spec connect.Spec) error {
		if spec.Procedure == pageProc {
			return connect.NewError(connect.CodePermissionDenied, denied.Error())
		}
		return nil
	}))
	s := &seen{}
	srv.Register(unary(echoSpec, newMoney, echo(s, nil)), unary(pageSpec, newMoney, echo(s, nil)))
	c := connect.NewClient(connectinprocess.New(srv))

	_, err := call(t.Context(), c, echoSpec, &commonv1.Money{})
	if connect.CodeOf(err) != connect.CodeUnauthenticated || detailOf(t, err).GetReason() != "unauthenticated" {
		t.Fatalf("no scope: %v", err)
	}
	ctx, sc := memberCtx(t.Context())
	if _, err := call(ctx, c, echoSpec, &commonv1.Money{}); err != nil || s.scope != sc {
		t.Fatalf("member: %v, scope %v", err, s.scope)
	}
	if _, err := call(ctx, c, pageSpec, &commonv1.Money{}); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("authorizer: %v", err)
	}
}

func TestAgentAuth(t *testing.T) {
	srv := connect.NewServer(rpc.AgentAuth(func(spec connect.Spec) []string {
		if spec.Procedure == agentProc {
			return []string{"records:read", "records:plan"}
		}
		return nil
	}))
	srv.Register(unary(agentSpec, newMoney, echo(&seen{}, nil)))
	c := connect.NewClient(connectinprocess.New(srv))
	ctx, _ := memberCtx(t.Context())

	if _, err := call(t.Context(), c, agentSpec, &commonv1.Money{}); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("no scope: %v", err)
	}
	_, err := call(ctx, c, agentSpec, &commonv1.Money{})
	if connect.CodeOf(err) != connect.CodePermissionDenied || detailOf(t, err).GetReason() != "forbidden_scope" {
		t.Fatalf("no caller: %v", err)
	}
	readOnly := rpc.WithCaller(ctx, rpc.Caller{Surface: rpc.SurfaceMCP, Scopes: []string{"records:read"}})
	_, err = call(readOnly, c, agentSpec, &commonv1.Money{})
	if connect.CodeOf(err) != connect.CodePermissionDenied || detailOf(t, err).GetParams()["scope"] != "records:plan" {
		t.Fatalf("missing scope: %v", err)
	}
	full := rpc.WithCaller(ctx, rpc.Caller{Surface: rpc.SurfaceMCP, Scopes: []string{"records:read", "records:plan"}})
	if _, err := call(full, c, agentSpec, &commonv1.Money{}); err != nil {
		t.Fatalf("full scopes: %v", err)
	}
}

// A procedure without a scope entry is denied to every caller, whatever scopes the token holds: the
// Agent server fails closed for a service registered without a generated tool table entry.
func TestAgentAuthDeniesUnlistedProcedures(t *testing.T) {
	everything := []string{"records:read", "records:plan", "records:apply", "jobs:run", "mail:read:self"}
	ctx, _ := memberCtx(t.Context())
	ctx = rpc.WithCaller(ctx, rpc.Caller{Surface: rpc.SurfaceMCP, Scopes: everything, Mail: true})
	for name, scopes := range map[string]rpc.ScopesFor{
		"nil table":   nil,
		"not listed":  func(connect.Spec) []string { return nil },
		"empty entry": func(connect.Spec) []string { return []string{} },
	} {
		t.Run(name, func(t *testing.T) {
			srv := connect.NewServer(rpc.AgentAuth(scopes))
			reached := &seen{}
			srv.Register(unary(agentSpec, newMoney, echo(reached, nil)))
			c := connect.NewClient(connectinprocess.New(srv))
			_, err := call(ctx, c, agentSpec, &commonv1.Money{})
			if connect.CodeOf(err) != connect.CodePermissionDenied || detailOf(t, err).GetReason() != "forbidden_scope" {
				t.Fatalf("unlisted procedure: %v", err)
			}
			if reached.scope.Valid() {
				t.Fatal("the handler ran")
			}
		})
	}
}

func TestHistory(t *testing.T) {
	kinds := map[string]history.Kind{pageProc: history.Import}
	srv := connect.NewServer(rpc.History(kinds))
	s := &seen{}
	srv.Register(unary(echoSpec, newMoney, echo(s, nil)), unary(pageSpec, newMoney, echo(s, nil)))
	c := connect.NewClient(connectinprocess.New(srv))

	// Over HTTP history.Middleware made the person's actor; the run stays, the label is the procedure.
	run := uuid.New()
	httpCtx := history.With(t.Context(), history.New(history.User, run, "POST"))
	if _, err := call(httpCtx, c, echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.User || s.actor.RunID != run || s.label != echoProc {
		t.Fatalf("http actor = %+v label %q", s.actor, s.label)
	}
	// An import procedure is an import, as /api/finance/imports is for REST.
	if _, err := call(httpCtx, c, pageSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.Import || s.actor.RunID != run {
		t.Fatalf("import actor = %+v", s.actor)
	}
	// Without an actor: the person's, with a fresh run per call.
	if _, err := call(t.Context(), c, echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.User || s.actor.RunID == uuid.Nil {
		t.Fatalf("no actor = %+v", s.actor)
	}
}

func TestAgentHistory(t *testing.T) {
	srv := connect.NewServer(rpc.AgentHistory(map[string]history.Kind{pageProc: history.Import}))
	s := &seen{}
	srv.Register(unary(echoSpec, newMoney, echo(s, nil)), unary(pageSpec, newMoney, echo(s, nil)))
	c := connect.NewClient(connectinprocess.New(srv))

	// The assistant's turn runs on the chat request's context, which holds the person's actor:
	// the agent's writes are still the agent's, each call a fresh run.
	run := uuid.New()
	chatCtx := history.With(t.Context(), history.New(history.User, run, "POST /api/agent/sessions/{id}/messages"))
	if _, err := call(chatCtx, c, echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	first := s.actor
	if first.Kind != history.Agent || first.RunID == uuid.Nil || first.RunID == run || s.label != echoProc {
		t.Fatalf("chat actor = %+v label %q", first, s.label)
	}
	// Without an actor (a schedule): the agent too.
	if _, err := call(t.Context(), c, echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.Agent || s.actor.RunID == uuid.Nil || s.actor.RunID == first.RunID {
		t.Fatalf("fallback actors = %+v, %+v", first, s.actor)
	}
	// The per-procedure kind still applies.
	if _, err := call(chatCtx, c, pageSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.Import || s.actor.RunID == run {
		t.Fatalf("import actor = %+v", s.actor)
	}
	// MCP keeps its own actor and run, and its label keeps the mcp prefix the history view reads.
	mcpRun := uuid.New()
	if _, err := call(history.With(t.Context(), history.New(history.MCPClient, mcpRun, "mcp")), c, echoSpec, &commonv1.Money{}); err != nil {
		t.Fatal(err)
	}
	if s.actor.Kind != history.MCPClient || s.actor.RunID != mcpRun || s.label != rpc.MCPLabelPrefix+echoProc {
		t.Fatalf("mcp actor = %+v label %q", s.actor, s.label)
	}
}

type auditRec struct {
	mu    sync.Mutex
	calls []rpc.Call
}

func (a *auditRec) RecordCall(_ context.Context, c rpc.Call) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, c)
}

func TestAudit(t *testing.T) {
	rec := &auditRec{}
	clock := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { clock = clock.Add(250 * time.Millisecond); return clock }
	srv := connect.NewServer(rpc.Audit(rec, now), rpc.Errors(slog.New(slog.DiscardHandler)))
	srv.Register(unary(agentSpec, newMoney, func(_ context.Context, m *commonv1.Money) (*commonv1.Money, error) {
		if m.GetCurrency() == "NFD" {
			return nil, apperr.NotFound
		}
		return m, nil
	}))
	c := connect.NewClient(connectinprocess.New(srv))
	ctx, sc := memberCtx(t.Context())
	ctx = rpc.WithCaller(ctx, rpc.Caller{Surface: rpc.SurfaceChat, TokenID: "tok-1"})
	if _, err := call(ctx, c, agentSpec, &commonv1.Money{Amount: "1", Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if _, err := call(ctx, c, agentSpec, &commonv1.Money{Currency: "NFD"}); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatal(err)
	}
	want := []rpc.Call{
		{Procedure: agentProc, UserID: sc.UserID.String(), Surface: rpc.SurfaceChat, TokenID: "tok-1", Duration: 250 * time.Millisecond},
		{Procedure: agentProc, UserID: sc.UserID.String(), Surface: rpc.SurfaceChat, TokenID: "tok-1", Code: connect.CodeNotFound,
			Reason: "not_found", Duration: 250 * time.Millisecond},
	}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("calls = %+v\nwant  %+v", rec.calls, want)
	}
}

// The servers New builds: validation, the error mapping and history in their places, a span per
// call, and the Agent server reachable in process with the caller's context.
func TestServers(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	tp := trace.NewTracerProvider(trace.WithSpanProcessor(spans))
	rec := &auditRec{}
	logs := &logSink{}
	srv, err := rpc.New(rpc.Config{Logger: slog.New(logs), TracerProvider: tp, Audit: rec,
		AgentScopes: func(connect.Spec) []string { return []string{"records:read"} }})
	if err != nil {
		t.Fatal(err)
	}
	pub, agent := &seen{}, &seen{}
	srv.Public.Register(unary(echoSpec, newMoney, echo(pub, failByCurrency)))
	srv.Agent.Register(unary(agentSpec, newMoney, echo(agent, failByCurrency)))
	public := connect.NewClient(connectinprocess.New(srv.Public))
	ctx, sc := memberCtx(t.Context())

	// protovalidate rejects before the handler: Money.amount has a pattern.
	_, err = call(ctx, public, echoSpec, &commonv1.Money{Amount: "12,30", Currency: "EUR"})
	if connect.CodeOf(err) != connect.CodeInvalidArgument || !slices.Equal(violationsOf(err), []string{"amount:string.pattern"}) {
		t.Fatalf("invalid: %v %v", err, violationsOf(err))
	}
	// Auth runs before validation: an outsider learns nothing about the message rules.
	if _, err := call(t.Context(), public, echoSpec, &commonv1.Money{Amount: "x"}); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("outsider: %v", err)
	}
	res, err := call(ctx, public, echoSpec, &commonv1.Money{Amount: "12.30", Currency: "EUR"})
	if err != nil || res.GetAmount() != "12.30" || pub.scope != sc || pub.actor.Kind != history.User || pub.label != echoProc {
		t.Fatalf("echo: %v %v, seen %+v", res, err, pub)
	}
	_, err = call(ctx, public, echoSpec, &commonv1.Money{Amount: "1", Currency: "NFD"})
	if ce, _ := errors.AsType[*connect.Error](err); connect.CodeOf(err) != connect.CodeInternal || ce.Message() != "internal error" {
		t.Fatalf("internal: %v", err)
	}
	if _, err := call(ctx, public, echoSpec, &commonv1.Money{Amount: "1", Currency: "CAN"}); connect.CodeOf(err) != connect.CodeCanceled {
		t.Fatalf("canceled: %v", err)
	}

	// Agent: the caller crosses in process; the actor is the agent's, the audit has the call.
	agentCtx := rpc.WithCaller(ctx, rpc.Caller{Surface: rpc.SurfaceMCP, Scopes: []string{"records:read"}, TokenID: "t1"})
	if _, err := call(agentCtx, srv.AgentClient(), agentSpec, &commonv1.Money{Amount: "1", Currency: "EUR"}); err != nil {
		t.Fatal(err)
	}
	if agent.scope != sc || agent.actor.Kind != history.Agent || agent.label != agentProc {
		t.Fatalf("agent seen %+v", agent)
	}
	if _, err := call(ctx, srv.AgentClient(), agentSpec, &commonv1.Money{Amount: "1", Currency: "EUR"}); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("agent without caller: %v", err)
	}
	if len(rec.calls) != 2 || rec.calls[0].Code != 0 || rec.calls[1].Code != connect.CodePermissionDenied || rec.calls[1].Reason != "forbidden_scope" {
		t.Fatalf("audit = %+v", rec.calls)
	}

	var names []string
	for _, s := range spans.Ended() {
		names = append(names, s.Name())
	}
	if !slices.Contains(names, "lifeholder.rpctest.v1.EchoService/Echo") || !slices.Contains(names, "lifeholder.rpctest.v1.EchoAgentService/Echo") {
		t.Fatalf("spans = %v", names)
	}
	// Only the hidden internal error is an ERROR line, and it never reached the client.
	for _, r := range logs.records {
		if r.Level == slog.LevelError && r.Message != "rpc failed" {
			t.Errorf("unexpected error log %q", r.Message)
		}
	}
}
