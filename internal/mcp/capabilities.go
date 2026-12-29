package mcp

import "github.com/siriusfreak/lifeholder/sdk/module"

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var _ module.PublicRouter = (*Module)(nil) // PublicRoutes

// UsePolicy sets the policy the endpoint and the RPC server serve the tools by: what each tool's
// result can carry and which tools are mail are collected from every module (module.Set.ToolTaint,
// MailScope), after the module set exists and so after New. Call it before RPC and before /mcp
// serves.
func (m *Module) UsePolicy(p Policy) {
	m.policy = p
	m.endpoint.policy = p
}
