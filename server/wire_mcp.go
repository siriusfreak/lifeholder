package server

import (
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/adk/tool"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/internal/mcp"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireMCP builds the MCP module (backlog #5): personal tokens and /mcp, serving the same tool
// registry as the chat agent (late-bound: it exists after module.NewSet). Its policy is set once
// the module set exists (mcp.Module.UsePolicy, mcpPolicy): the modules' mail tools are served only
// to tokens with allow_mail; search_records and propose_rule narrow themselves to what is not mail
// for the others (§9.11).
//
// ops are the operator tools (§9.67, late-bound like tools), served only to tokens with
// allow_write and never to the chat agent.
func wireMCP(d wireDeps, tools, ops func() *agenttools.Registry) (*mcp.Module, error) {
	cfg, err := mcp.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	cfg.Version = version
	return mcp.New(cfg, mcp.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Tools: lazyRegistry(tools),
		Ops: lazyRegistry(ops), Policy: mcpPolicy(nil, nil), Sessions: actions.NewSessions(d.Pools, d.Now),
		Calls: d.Calls, Limiter: limiterOf(d), Clock: clockFunc(d.Now), Logger: d.Logger})
}

// limiterOf is d's Postgres limiter, or nil (the endpoint then keeps the budgets in memory).
func limiterOf(d wireDeps) agenttools.Limiter {
	if d.Limiter == nil {
		return nil
	}
	return d.Limiter
}

// enableMCPOAuth turns on the OAuth sign-in of MCP clients unless MCP_OAUTH_ENABLED=false (§9.70): the
// web's verifier (same issuer, role, roles claim and JWKS cache) narrowed to the MCP client's audience and
// azp, and identity's sub lookup that never binds a new member.
func enableMCPOAuth(m *mcp.Module, web *httpx.JWTVerifier, members mcp.Members, cfg config.Config, logger *slog.Logger) error {
	oc := m.OAuthConfig()
	if !oc.Enabled {
		return nil
	}
	if web == nil {
		if oc.Required {
			return errors.New("MCP_OAUTH_ENABLED needs OIDC_ISSUER (not DEV_AUTH_USER)")
		}
		return nil // DEV_AUTH_USER: personal tokens only
	}
	v, err := web.ForClient(oc.Audience, oc.ClientID)
	if err != nil {
		return err
	}
	if err := m.EnableOAuth(mcp.OAuth{Verifier: v, Members: members, Issuer: cfg.OIDC.Issuer, PublicOrigin: cfg.PublicOrigin,
		ClientID: oc.ClientID}); err != nil {
		return err
	}
	logger.Info("mcp: OAuth sign-in on", "client_id", oc.ClientID, "audience", oc.Audience)
	return nil
}

// mcpOps builds the MCP operator registry (§9.67): apply, revert and list the person's MCP changes
// (actions.Proposals), retry or run their jobs (syshealth, the run_job allow-list). It is a second
// registry on purpose: agenttools.NewRegistry, which the chat agent gets, refuses operator tools.
func mcpOps(p *actions.Proposals, health *syshealth.Service, triggers *jobctl.Set, generated ...agenttools.Tool) (*agenttools.Registry, error) {
	all, err := actions.OpTools(p)
	if err != nil {
		return nil, err
	}
	retry, err := health.OpTools()
	if err != nil {
		return nil, err
	}
	run, err := triggers.Tool()
	if err != nil {
		return nil, err
	}
	all = append(append(append(all, retry...), run), generated...)
	return agenttools.NewOpsRegistry(all...)
}

// coreTools is the core's registry of tools generated from proto (gen/go/lhtools, ARCH-V2 §3.2):
// one registry over every *AgentService under proto/; a plugin's generator run writes its own
// (registry_package=, manifest=: cmd/protoc-gen-lh-tools), which the plugin provides
// (module.GeneratedToolsProvider, ADR 0001 §9). What belongs to a unit
// the process does not build (absent; nil: none) is left out: a disabled unit's tools, scopes and
// action defaults are absent with it (ADR 0001 §6). A tool's unit is its procedure's proto package
// (lifeholder.<unit>.v1, as module.Set.Generated checks for a unit's own registry), an action
// kind's the part before its first dot.
type coreTools struct{ absent func(unit string) bool }

var (
	_ module.GeneratedToolsProvider = coreTools{}
	_ module.ToolTaintProvider      = coreTools{}
)

// builds reports whether the process builds the unit of a procedure or an action kind.
func (c coreTools) builds(unit string) bool { return c.absent == nil || !c.absent(unit) }

// procedureUnit is the unit of a procedure of package lifeholder.<unit>.v1 ("" for another one).
func procedureUnit(procedure string) string {
	rest, ok := strings.CutPrefix(procedure, "/lifeholder.")
	if !ok {
		return ""
	}
	unit, _, _ := strings.Cut(rest, ".")
	return unit
}

// GeneratedTools implements module.GeneratedToolsProvider.
func (c coreTools) GeneratedTools(cl *connect.Client) ([]agenttools.Tool, error) {
	all, err := lhtools.Tools(cl)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, t := range all {
		if spec, ok := agenttools.ProtoSpec(t); ok && !c.builds(procedureUnit(spec.Procedure)) {
			continue
		}
		out = append(out, t)
	}
	return out, nil
}

// AgentScopes implements module.GeneratedToolsProvider: lhtools.ScopesFor of every generated tool's
// procedure (the generator gives each at least one; any other procedure has none).
func (c coreTools) AgentScopes() map[string][]string {
	out := make(map[string][]string, len(lhtools.Specs))
	for _, s := range lhtools.Specs {
		if c.builds(procedureUnit(s.Procedure)) {
			out[s.Procedure] = lhtools.ScopesFor(connect.Spec{Procedure: s.Procedure})
		}
	}
	return out
}

// ActionDefaults implements module.GeneratedToolsProvider.
func (c coreTools) ActionDefaults() map[string]agenttools.ActionDefault {
	out := maps.Clone(lhtools.ActionDefaults)
	maps.DeleteFunc(out, func(kind string, _ agenttools.ActionDefault) bool {
		unit, _, _ := strings.Cut(kind, ".")
		return !c.builds(unit)
	})
	return out
}

// ToolTaint implements module.ToolTaintProvider: what each generated tool's result can carry, as
// its proto option declares it (untrusted_sources, reads_mail: lhtools.Sources, ADR 0001 §9), for
// the units the process builds. The generator refuses a tool without a declaration, so every
// generated tool is here and none falls back to SourceTable.Of's default.
func (c coreTools) ToolTaint() agenttools.SourceTable {
	out := make(agenttools.SourceTable, len(lhtools.Specs))
	for _, s := range lhtools.Specs {
		if name := s.Tool.GetName(); c.builds(procedureUnit(s.Procedure)) {
			out[name] = lhtools.Sources[name]
		}
	}
	return out
}

// generatedTools builds the generated tools of every registry (module.Generated) over the Agent
// server, split into ordinary tools (read, plan, propose, ask: both registries) and operator tools
// (apply, ops: MCP's ops registry only, as for the hand-written ones).
func generatedTools(gen *module.Generated, servers *rpc.Servers) (plain, ops []agenttools.Tool, err error) {
	all, err := gen.Tools(servers.AgentClient())
	if err != nil {
		return nil, nil, err
	}
	for _, t := range all {
		if _, op := agenttools.Op(t); op {
			ops = append(ops, t)
		} else {
			plain = append(plain, t)
		}
	}
	return plain, ops, nil
}

// mailSubjectKinds are the record kinds that are mail (§9.11): emails, and what was read from them.
// Search takes them when it is built, before the module set exists; newApp refuses to start unless
// they are the kinds the modules declare (module.MailScope.SubjectKinds), until search reads those
// itself.
var mailSubjectKinds = []string{mail.SubjectEmail, mail.SubjectExtraction}

// toolCodes are the error codes of the modules' sentinel errors that reach a tool (the envelope's
// {code, message, retryable, hint}, AGENT-FIRST §3.1); any other error is "failed".
func toolCodes() []agenttools.CodeRule {
	return []agenttools.CodeRule{
		{Err: actions.ErrNotFound, Code: agenttools.CodeNotFound, Hint: "list_changes shows the plans this token made"},
		{Err: actions.ErrConflict, Code: agenttools.CodeConflict},
		{Err: actions.ErrInvalid, Code: agenttools.CodeInvalidArgument},
		{Err: actions.ErrUnknownKind, Code: agenttools.CodeInvalidArgument},
		{Err: actions.ErrPolicyForbidden, Code: agenttools.CodeForbiddenScope,
			Hint: actions.HintText(actions.HintPolicyForbidden, "en")},
		{Err: actions.ErrForbidden, Code: agenttools.CodeForbiddenScope},
		{Err: actions.ErrNeedsApproval, Code: agenttools.CodeNeedsApproval, Hint: "the person approves it in the lifeholder app"},
		{Err: actions.ErrTooMany, Code: agenttools.CodeBudgetExceeded, Hint: "apply or discard open plans first, or send fewer items"},
	}
}

// mcpPolicy is the MCP endpoint's policy: mailTools (module.MailScope.Tools) only with allow_mail,
// sources what each tool's result can carry (module.Set.ToolTaint for the hand-written tools,
// coreTools.ToolTaint for the generated ones; the agent reads the same table), the error codes of
// the envelope.
func mcpPolicy(mailTools []string, sources agenttools.SourceTable) mcp.Policy {
	// search_records and propose_rule narrow themselves for a caller without mail
	// (agenttools.MailAllowed), on every surface.
	return mcp.Policy{MailTools: slices.Clone(mailTools), Sources: sources, Codes: toolCodes()}
}

// lazyRegistry is mcp.Tools over the registry newApp builds after the modules.
type lazyRegistry func() *agenttools.Registry

func (l lazyRegistry) BuildWhere(s scope.Scope, keep func(agenttools.Tool) bool) []tool.Tool {
	if r := l(); r != nil {
		return r.BuildWhere(s, keep)
	}
	return nil
}

func (l lazyRegistry) NamesWhere(keep func(agenttools.Tool) bool) []string {
	if r := l(); r != nil {
		return r.NamesWhere(keep)
	}
	return nil
}
