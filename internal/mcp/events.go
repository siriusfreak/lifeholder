package mcp

import "github.com/siriusfreak/lifeholder/sdk/events"

// SubjectToken is the subject kind of the module's events: an mcp_tokens row.
const SubjectToken = "mcp_token"

// Event kinds. They carry ids and the tool name only, never arguments or results.
const (
	KindTokenCreated = "mcp.token_created"
	KindTokenRevoked = "mcp.token_revoked"
	KindTokenUpdated = "mcp.token_updated"
	KindToolCalled   = "mcp.tool_called"
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindTokenCreated, SubjectKind: SubjectToken, Description: "a personal MCP token was created, or a member's OAuth client row on its first call (payload {kind: oauth}); private"},
		{Kind: KindTokenRevoked, SubjectKind: SubjectToken, Description: "a personal MCP token was revoked, or an OAuth client blocked for the member"},
		{Kind: KindTokenUpdated, SubjectKind: SubjectToken, Description: "the owner changed an MCP token's access; payload {allow_write, allow_mail, enabled} (the changed ones)"},
		{Kind: KindToolCalled, SubjectKind: SubjectToken,
			Description: "an MCP client called an agent tool with this token; payload {tool} plus the proposal, job or trigger ids it acted on (audit)"},
	}
}
