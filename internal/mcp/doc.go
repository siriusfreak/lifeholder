// Package mcp serves the household's agent tools to external MCP clients (Claude Code, Claude
// Desktop) over Streamable HTTP at /mcp (backlog #5).
//
// Each request carries a personal bearer token (table mcp_tokens: only its SHA-256 is stored,
// revocable, per user). The token resolves to the owner's scope.Scope, and the request is served
// by the same agenttools registry the in-app chat agent uses, built for that scope: RLS decides
// what the token sees exactly as in the app, so the spouse's token never sees the owner's private
// rows. Without allow_write, mutating tools are the registry's proposing tools: a call creates a
// proposal the owner approves in the app and changes nothing else. With allow_write (§9.67, set by
// the owner in the app) the token also gets the plan_* corrections and the operator registry
// (apply_changes, revert_change, list_changes, discard_plans, retry_jobs, run_job): it applies only its own plans,
// within 30 minutes, of MCP-applicable kinds, and changing operator calls have an hourly budget.
// Mail (§9.11) is off unless the token has allow_mail: mail-only tools are left out and tools that
// also reach mail get their arguments narrowed (Policy). Every tool call is audited as event
// mcp.tool_called carrying the tool name (and, for operator calls, the ids they act on), and each
// token is rate limited.
//
// Instead of a personal token a client may sign in with Keycloak (§9.70, oauth.go): an access token
// of the MCP OAuth client resolves, through the member's already bound sub, to that member's
// mcp_tokens row of kind oauth (created read-only on first use), which then works like a token. 401s
// name the protected resource metadata served at /.well-known/oauth-protected-resource.
//
// The server is stateless (no Mcp-Session-Id): every POST is authenticated on its own, so a
// revoked token is refused on its next request.
package mcp
