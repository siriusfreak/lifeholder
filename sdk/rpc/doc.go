// Package rpc serves the protobuf API over Connect (ARCH-V2 §2.7, §2.8). It owns two
// connect.Servers:
//
//   - Public holds the UI services (lifeholder.<module>.v1.<X>Service). Mount puts each of its
//     procedures on the app's mux at /lifeholder.<module>.v1.<X>Service/<Method>, next to /api/,
//     behind the same httpx.Chain as the REST API (auth from the gateway's bearer token, history
//     actor, CSRF, idempotency), so REST and RPC share one authentication point.
//   - Agent holds the *AgentService tools of MCP, the assistant and schedules. It is never mounted
//     on HTTP: AgentClient reaches it in process (connectinprocess), with the caller's scope, token
//     (Caller) and history actor in the context, so a browser session cannot call a tool past the
//     token's scopes, mode, budgets and audit. Mount refuses an *AgentService on Public.
//
// Interceptors, outermost first (connect.NewServer runs its first argument outermost):
//
//	Public: otel → auth → validate → errors → history
//	Agent:  otel → audit → agent auth → validate → errors → agent history
//
// otel is outermost so refused calls get a span and the span carries the final code; audit sits
// outside auth so a call refused for its scope is still recorded; errors sits inside validate and
// auth, whose errors are Connect errors already, and outside history and the handler, whose
// apperr, FieldError and plain errors it converts.
//
// Uploads, downloads, the SSE event bus, the offline outbox, /mcp and the OAuth callbacks stay
// plain HTTP (§2.5).
//
// Stability: experimental
package rpc
