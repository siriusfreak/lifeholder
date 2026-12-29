package rpc

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Errors turns what a handler returns into the error the client sees (ARCH-V2 §2.6):
//
//   - *apperr.Error: its catalogue Connect code, its message and an ErrorDetail, plus
//     buf.validate.Violations when it carries Fields (its code stays its own);
//   - apperr.FieldError (one, or several joined): CodeInvalidArgument with buf.validate.Violations
//     and an invalid_argument ErrorDetail, the shape the validate interceptor gives rule
//     violations, so the web app maps both the same way;
//   - context.Canceled (the client went away): CodeCanceled, logged at INFO, never ERROR (B2);
//     context.DeadlineExceeded: CodeDeadlineExceeded at WARN;
//   - a *connect.Error: unchanged;
//   - anything else: CodeInternal with a neutral message and an internal ErrorDetail. The error
//     itself goes to the log (ERROR) and stays the cause for the span, never to the client.
//
// A Connect error the handler built itself is logged at ERROR only for the server-fault codes.
func Errors(logger *slog.Logger) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			err := next(ctx, spec, stream)
			if err == nil {
				return nil
			}
			return toConnect(ctx, logger, spec.Procedure, err)
		}
	}
}

func toConnect(ctx context.Context, logger *slog.Logger, procedure string, err error) error {
	attrs := []slog.Attr{slog.String("procedure", procedure), slog.String("error", err.Error())}
	switch {
	case clientGone(ctx, err):
		logger.LogAttrs(ctx, slog.LevelInfo, "rpc canceled by the client", attrs...)
		return connect.NewError(connect.CodeCanceled, "canceled").WithCause(err)
	case errors.Is(err, context.DeadlineExceeded):
		logger.LogAttrs(ctx, slog.LevelWarn, "rpc deadline exceeded", attrs...)
		return connect.NewError(connect.CodeDeadlineExceeded, "deadline exceeded").WithCause(err)
	}
	if ce, ok := errors.AsType[*connect.Error](err); ok {
		if serverFault(ce.Code()) {
			logger.LogAttrs(ctx, slog.LevelError, "rpc failed", attrs...)
		}
		return err
	}
	if fields := fieldErrors(err); len(fields) > 0 {
		return withDetails(connect.NewError(connect.CodeInvalidArgument, fieldMessage(fields)).WithCause(err),
			violations(fields), apperr.Detail(commonv1.AppError_APP_ERROR_INVALID_ARGUMENT, nil, ""))
	}
	if ae, ok := errors.AsType[*apperr.Error](err); ok {
		// Spec is the catalogue's entry, or for APP_ERROR_EXTENSION the unit's own reason (its
		// Connect code and retryable flag, ADR 0002 §4); an extension without a valid reason is
		// internal.
		if s, known := ae.Spec(); known {
			if serverFault(s.RPC) {
				logger.LogAttrs(ctx, slog.LevelError, "rpc failed", attrs...)
			}
			msg := ae.Message
			if msg == "" {
				msg = s.Reason
			}
			details := []proto.Message{ae.Detail()}
			if len(ae.Fields) > 0 {
				details = append(details, violations(ae.Fields))
			}
			return withDetails(connect.NewError(s.RPC, msg).WithCause(err), details...)
		}
	}
	logger.LogAttrs(ctx, slog.LevelError, "rpc failed", attrs...)
	return withDetails(connect.NewError(connect.CodeInternal, "internal error").WithCause(err),
		apperr.Detail(commonv1.AppError_APP_ERROR_INTERNAL, nil, ""))
}

// clientGone is a cancellation of the call itself: the request context ended because the client
// hung up (or its stream was reset), not a deadline.
func clientGone(ctx context.Context, err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	if connect.CodeOf(err) == connect.CodeCanceled {
		return true
	}
	return ctx.Err() != nil && errors.Is(context.Cause(ctx), context.Canceled)
}

func serverFault(c connect.Code) bool {
	switch c {
	case connect.CodeInternal, connect.CodeUnknown, connect.CodeDataLoss, connect.CodeUnimplemented:
		return true
	}
	return false
}

// fieldErrors collects every FieldError in err's tree (errors.Join of several checks included).
func fieldErrors(err error) []*apperr.FieldError {
	var out []*apperr.FieldError
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		if fe, ok := e.(*apperr.FieldError); ok {
			out = append(out, fe)
			return
		}
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, c := range u.Unwrap() {
				walk(c)
			}
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		}
	}
	walk(err)
	return out
}

func fieldMessage(fields []*apperr.FieldError) string {
	parts := make([]string, len(fields))
	for i, f := range fields {
		parts[i] = f.Error()
	}
	return strings.Join(parts, "; ")
}

// violations writes FieldErrors as protovalidate does: field path by proto name, rule id, message.
func violations(fields []*apperr.FieldError) *validatepb.Violations {
	out := &validatepb.Violations{}
	for _, f := range fields {
		v := &validatepb.Violation{RuleId: proto.String(f.RuleID), Message: proto.String(f.Message)}
		if f.Field != "" {
			path := &validatepb.FieldPath{}
			for name := range strings.SplitSeq(f.Field, ".") {
				path.Elements = append(path.Elements, &validatepb.FieldPathElement{FieldName: proto.String(name)})
			}
			v.Field = path
		}
		out.Violations = append(out.Violations, v)
	}
	return out
}

func withDetails(e *connect.Error, msgs ...proto.Message) *connect.Error {
	for _, m := range msgs {
		if d, err := connectproto.NewErrorDetail(m); err == nil {
			e = e.WithDetail(d)
		}
	}
	return e
}
