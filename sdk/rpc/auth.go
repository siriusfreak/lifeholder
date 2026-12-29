package rpc

import (
	"context"
	"slices"

	"connectrpc.com/connect/v2"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Surface is where an agent call comes from (AGENT-FIRST §3.3).
type Surface string

// Surfaces.
const (
	SurfaceMCP      Surface = "mcp"
	SurfaceChat     Surface = "chat"
	SurfaceSchedule Surface = "schedule"
)

// Mode is how much a token may apply on its own (ag-consent).
type Mode string

// Modes.
const (
	ModeInteractive Mode = "interactive"
	ModeAutonomous  Mode = "autonomous"
)

// Caller is the agent-side credential of a call to the Agent server: who calls (the MCP token,
// the assistant, a schedule), with which scopes and mode, and whether it may read mail. The entry
// point that authenticated the token (/mcp, the chat turn, the scheduler) puts it in the context
// with WithCaller before it calls AgentClient; nothing reads it from HTTP headers.
type Caller struct {
	Surface Surface
	// Scopes are the token's scopes (records:read, records:plan, records:apply, jobs:run,
	// mail:read:self).
	Scopes []string
	Mode   Mode
	// Mail is the token's permanent mail taint (ag-mail-taint).
	Mail bool
	// TokenID identifies the token or session for audit; never a secret.
	TokenID string
}

// Has reports whether the caller holds scope s.
func (c Caller) Has(s string) bool { return slices.Contains(c.Scopes, s) }

type callerKey struct{}

// WithCaller returns ctx carrying c.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the Caller in ctx, if any.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok
}

// Authorizer checks a method's own rights (from its (lifeholder.common.v1.rpc) option once the UI
// services have one, ARCH-V2 §2.2) after the caller is known to be authenticated. nil allows every authenticated caller.
type Authorizer func(ctx context.Context, spec connect.Spec) error

// Auth is the Public server's rpcauth: the HTTP chain's auth middleware has already verified the
// bearer token and put the member's scope in the context, so a call without a valid scope is
// CodeUnauthenticated (it can only come from wiring that skipped the chain). authorize, if set,
// then checks the method.
func Auth(authorize Authorizer) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if err := requireScope(ctx); err != nil {
				return err
			}
			if authorize != nil {
				if err := authorize(ctx, spec); err != nil {
					return err
				}
			}
			return next(ctx, spec, stream)
		}
	}
}

// ScopesFor returns the token scopes a procedure needs: lhtools.ScopesFor, generated from the
// (lifeholder.agent.v1.tool) options (every tool names at least one). nil or an empty result means
// the procedure has no scope entry, and AgentAuth denies it.
type ScopesFor func(spec connect.Spec) []string

// AgentAuth is the Agent server's rpcauth: besides the member's scope it requires a Caller (there
// is no path to an *AgentService without the token that /mcp, the chat or a schedule checked), and
// every scope scopes names for the method; a missing one is CodePermissionDenied with the
// forbidden_scope detail (the /mcp layer answers OAuth clients with a 403 step-up separately).
//
// It fails closed: a procedure scopes names no scope for (a hand-written service registered on the
// Agent server, a module whose tools were not regenerated into the table, a nil scopes) is
// CodePermissionDenied for every caller, so nothing on the Agent server is reachable without the
// scopes its tool declares.
func AgentAuth(scopes ScopesFor) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			if err := requireScope(ctx); err != nil {
				return err
			}
			c, ok := CallerFrom(ctx)
			if !ok {
				return withDetails(connect.NewError(connect.CodePermissionDenied, "agent services need an agent caller"),
					apperr.Detail(commonv1.AppError_APP_ERROR_FORBIDDEN_SCOPE, nil, ""))
			}
			var need []string
			if scopes != nil {
				need = scopes(spec)
			}
			if len(need) == 0 {
				return withDetails(connect.NewError(connect.CodePermissionDenied, "procedure "+spec.Procedure+" declares no token scopes"),
					apperr.Detail(commonv1.AppError_APP_ERROR_FORBIDDEN_SCOPE, nil, ""))
			}
			for _, s := range need {
				if !c.Has(s) {
					return withDetails(connect.NewError(connect.CodePermissionDenied, "the token lacks scope "+s),
						apperr.Detail(commonv1.AppError_APP_ERROR_FORBIDDEN_SCOPE, map[string]string{"scope": s}, ""))
				}
			}
			return next(ctx, spec, stream)
		}
	}
}

func requireScope(ctx context.Context) error {
	if sc, ok := scope.From(ctx); ok && sc.Valid() {
		return nil
	}
	return withDetails(connect.NewError(connect.CodeUnauthenticated, "unauthenticated"),
		apperr.Detail(commonv1.AppError_APP_ERROR_UNAUTHENTICATED, nil, ""))
}
