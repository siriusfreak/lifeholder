package rpc_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The test service is hand-written the way protoc-gen-connect-go v2 writes a service, on messages
// of lifeholder.common.v1 (Money has protovalidate rules), so the package needs no test protos.
const (
	echoProc  = "/lifeholder.rpctest.v1.EchoService/Echo"
	pageProc  = "/lifeholder.rpctest.v1.EchoService/Page"
	countProc = "/lifeholder.rpctest.v1.EchoService/Count"
	agentProc = "/lifeholder.rpctest.v1.EchoAgentService/Echo"
)

var (
	echoSpec = connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: echoProc}
	// Page is read-only (NO_SIDE_EFFECTS), so a Connect client may send it as GET.
	pageSpec  = connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: pageProc, IdempotencyLevel: connect.IdempotencyNoSideEffects}
	countSpec = connect.Spec{StreamType: connect.StreamTypeServer, Procedure: countProc}
	agentSpec = connect.Spec{StreamType: connect.StreamTypeUnary, Procedure: agentProc}
)

// seen is what a handler observed in its context.
type seen struct {
	mu     sync.Mutex
	scope  scope.Scope
	actor  history.Actor
	label  string
	caller bool
}

func (s *seen) record(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scope, _ = scope.From(ctx)
	s.actor, _ = history.From(ctx)
	s.label = s.actor.Label()
}

// echo answers Money with the same Money; a handler error is chosen by currency so tests can
// reach every branch of the error interceptor through the real servers.
func echo(s *seen, fail func(currency string) error) func(context.Context, *commonv1.Money) (*commonv1.Money, error) {
	return func(ctx context.Context, m *commonv1.Money) (*commonv1.Money, error) {
		s.record(ctx)
		if fail != nil {
			if err := fail(m.GetCurrency()); err != nil {
				return nil, err
			}
		}
		return m, nil
	}
}

func unary[Req, Res proto.Message](spec connect.Spec, newReq func() Req, fn func(context.Context, Req) (Res, error)) connect.Method {
	return connect.Method{Spec: spec, Handler: func(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
		req := newReq()
		if err := stream.Receive(req); err != nil {
			return err
		}
		res, err := fn(ctx, req)
		if err != nil {
			return err
		}
		return stream.Send(res)
	}}
}

func newMoney() *commonv1.Money { return &commonv1.Money{} }

// count streams n Money messages (n = the request's amount), one per Send; currency SLO waits
// slowGap between them.
func count(ctx context.Context, _ connect.Spec, stream connect.ServerStream) error {
	req := &commonv1.Money{}
	if err := stream.Receive(req); err != nil {
		return err
	}
	var n int
	if _, err := fmt.Sscan(req.GetAmount(), &n); err != nil {
		return err
	}
	for i := range n {
		if err := ctx.Err(); err != nil {
			return err
		}
		if req.GetCurrency() == "SLO" && i > 0 {
			time.Sleep(slowGap)
		}
		if err := stream.Send(&commonv1.Money{Amount: fmt.Sprint(i), Currency: req.GetCurrency()}); err != nil {
			return err
		}
	}
	return nil
}

const slowGap = 60 * time.Millisecond

func failByCurrency(cur string) error {
	switch cur {
	case "NFD":
		return errors.New("db: secret table lh_x broke") // must not reach the client
	case "CAN":
		return fmt.Errorf("query: %w", context.Canceled)
	}
	return nil
}

func call(ctx context.Context, c *connect.Client, spec connect.Spec, req *commonv1.Money) (*commonv1.Money, error) {
	res := &commonv1.Money{}
	if err := c.CallUnary(ctx, spec, req, res); err != nil {
		return nil, err
	}
	return res, nil
}

func memberCtx(ctx context.Context) (context.Context, scope.Scope) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	return scope.With(ctx, sc), sc
}

func detailOf(t *testing.T, err error) *commonv1.ErrorDetail {
	t.Helper()
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		t.Fatalf("not a connect error: %v", err)
	}
	for _, d := range ce.Details() {
		if m, uerr := connectproto.UnmarshalErrorDetail(d); uerr == nil {
			if ed, ok := m.(*commonv1.ErrorDetail); ok {
				return ed
			}
		}
	}
	return nil
}

func violationsOf(err error) []string {
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return nil
	}
	var out []string
	for _, d := range ce.Details() {
		if m, uerr := connectproto.UnmarshalErrorDetail(d); uerr == nil {
			if v, ok := m.(*validatepb.Violations); ok {
				for _, x := range v.GetViolations() {
					var names []string
					for _, e := range x.GetField().GetElements() {
						names = append(names, e.GetFieldName())
					}
					out = append(out, strings.Join(names, ".")+":"+x.GetRuleId())
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// logSink keeps log records for level checks.
type logSink struct {
	mu      sync.Mutex
	records []slog.Record
}

func (l *logSink) Enabled(context.Context, slog.Level) bool { return true }
func (l *logSink) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, r.Clone())
	return nil
}
func (l *logSink) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logSink) WithGroup(string) slog.Handler      { return l }

func (l *logSink) levels() []slog.Level {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]slog.Level, len(l.records))
	for i, r := range l.records {
		out[i] = r.Level
	}
	return out
}

func (l *logSink) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var b strings.Builder
	for _, r := range l.records {
		fmt.Fprintf(&b, "%s %s", r.Level, r.Message)
		r.Attrs(func(a slog.Attr) bool {
			fmt.Fprintf(&b, " %s=%v", a.Key, a.Value)
			return true
		})
		b.WriteString("\n")
	}
	return b.String()
}
