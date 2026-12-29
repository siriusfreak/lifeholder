package rpc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Call is one audited agent call (AGENT-FIRST §3.5): which procedure, for whom, how it ended and
// how long it took. It never holds arguments, results or record content.
type Call struct {
	Procedure string
	UserID    string
	Surface   Surface
	TokenID   string
	// Code is the Connect code; 0 (connect has no "OK" constant) when the call succeeded.
	Code connect.Code
	// Reason is the catalogue reason of the error detail, if the error carried one.
	Reason   string
	Duration time.Duration
}

// AuditSink stores audited calls. The agent_calls table (A0.x) implements it; until then LogAudit.
type AuditSink interface {
	RecordCall(ctx context.Context, c Call)
}

// Audit records every call of the server it runs on in sink, after the call ended; it must not
// fail the call, so a sink handles its own errors.
func Audit(sink AuditSink, now func() time.Time) connect.ServerInterceptor {
	if now == nil {
		now = time.Now
	}
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			start := now()
			err := next(ctx, spec, stream)
			c := Call{Procedure: spec.Procedure, Duration: now().Sub(start)}
			if sc, ok := scope.From(ctx); ok {
				c.UserID = sc.UserID.String()
			}
			if caller, ok := CallerFrom(ctx); ok {
				c.Surface, c.TokenID = caller.Surface, caller.TokenID
			}
			if err != nil {
				c.Code = connect.CodeOf(err)
				c.Reason = reasonOf(err)
			}
			sink.RecordCall(context.WithoutCancel(ctx), c)
			return err
		}
	}
}

func reasonOf(err error) string {
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return ""
	}
	for _, d := range ce.Details() {
		if m, uerr := connectproto.UnmarshalErrorDetail(d); uerr == nil {
			if ed, isDetail := m.(*commonv1.ErrorDetail); isDetail {
				return ed.GetReason()
			}
		}
	}
	return ""
}

// LogAudit writes each call as an INFO line "agent call".
func LogAudit(logger *slog.Logger) AuditSink { return logAudit{logger} }

type logAudit struct{ logger *slog.Logger }

func (l logAudit) RecordCall(ctx context.Context, c Call) {
	code := "ok"
	if c.Code != 0 {
		code = c.Code.String()
	}
	l.logger.LogAttrs(ctx, slog.LevelInfo, "agent call",
		slog.String("procedure", c.Procedure), slog.String("surface", string(c.Surface)),
		slog.String("token", c.TokenID), slog.String("code", code), slog.String("reason", c.Reason),
		slog.Int64("duration_ms", c.Duration.Milliseconds()))
}
