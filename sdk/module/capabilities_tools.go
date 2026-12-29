package module

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// GeneratedToolsProvider is a registry of agent tools generated from proto *AgentService methods
// (lists 6, 7; ADR 0001 §9): the tools over the in-process Agent server's client, the token scopes
// each of its procedures needs and the autonomy policy's default per action kind its tools record.
// A module's procedures lie in its own lifeholder.<module> package.
//
// Until the generator writes a registry per unit, the core's one registry (gen/go/lhtools) is
// passed to Set.Generated as an extra provider by the composition root.
type GeneratedToolsProvider interface {
	GeneratedTools(c *connect.Client) ([]agenttools.Tool, error)
	// AgentScopes are the scopes per procedure (rpc.Config.AgentScopes): a procedure no provider
	// names is denied (rpc.AgentAuth fails closed).
	AgentScopes() map[string][]string
	// ActionDefaults are the policy's defaults per action kind (be-Q15).
	ActionDefaults() map[string]agenttools.ActionDefault
}

// Generated is the merged generated registries: the modules' and the extra providers'.
type Generated struct {
	providers []Provided[GeneratedToolsProvider]
	scopes    map[string][]string
	defaults  map[string]agenttools.ActionDefault
}

// coreRegistry names an extra provider in messages.
const coreRegistry = "(core registry)"

// Generated merges the generated registries of the modules (module order) and extra (the core's,
// in the root). A procedure or an action kind two providers name is an error; so is a module's
// procedure outside its proto package.
func (s *Set) Generated(extra ...GeneratedToolsProvider) (*Generated, error) {
	ps, err := Capabilities[GeneratedToolsProvider](s)
	if err != nil {
		return nil, err
	}
	for _, x := range extra {
		ps = append(ps, Provided[GeneratedToolsProvider]{Module: coreRegistry, Value: x})
	}
	g := &Generated{providers: ps, scopes: map[string][]string{}, defaults: map[string]agenttools.ActionDefault{}}
	procs, kinds := owners{}, owners{}
	for _, p := range ps {
		scopes := p.Value.AgentScopes()
		for _, proc := range slices.Sorted(maps.Keys(scopes)) {
			if pkg := "/lifeholder." + p.Module + "."; p.Module != coreRegistry && !strings.HasPrefix(proc, pkg) {
				return nil, fmt.Errorf("module %s: generated tool procedure %s outside %s*", p.Module, proc, pkg)
			}
			if err := procs.claim("agent procedure", proc, p.Module); err != nil {
				return nil, err
			}
			g.scopes[proc] = slices.Clone(scopes[proc])
		}
		defaults := p.Value.ActionDefaults()
		for _, kind := range slices.Sorted(maps.Keys(defaults)) {
			if err := kinds.claim("action default", kind, p.Module); err != nil {
				return nil, err
			}
			g.defaults[kind] = defaults[kind]
		}
	}
	return g, nil
}

// ScopesFor is rpc.Config.AgentScopes: the scopes the procedure of spec needs, nil for one that is
// no generated tool's (denied).
func (g *Generated) ScopesFor(spec connect.Spec) []string { return g.scopes[spec.Procedure] }

// ActionDefaults are the policy's defaults per action kind of every provider.
func (g *Generated) ActionDefaults() map[string]agenttools.ActionDefault {
	return maps.Clone(g.defaults)
}

// Tools builds every provider's tools over c (rpc.Servers.AgentClient, after the modules' RPC is
// registered). A tool name two providers build is an error.
func (g *Generated) Tools(c *connect.Client) ([]agenttools.Tool, error) {
	var out []agenttools.Tool
	seen := owners{}
	for _, p := range g.providers {
		ts, err := p.Value.GeneratedTools(c)
		if err != nil {
			return nil, fmt.Errorf("%s: generated tools: %w", p.Module, err)
		}
		for _, t := range ts {
			if err := seen.claim("generated tool", t.Name(), p.Module); err != nil {
				return nil, err
			}
			out = append(out, t)
		}
	}
	return out, nil
}

// ToolTaintProvider is a module whose agent tools return untrusted text (list 6, AGENT-FIRST §1.4,
// §1.6): what each tool's result can carry, keyed by tool name, which marks the agent session that
// read it. A tool no module names carries statement text (agenttools.SourceTable.Of). Until the
// tools' own specs declare it (ADR 0001 §9), the module that serves a tool declares it here.
type ToolTaintProvider interface {
	ToolTaint() agenttools.SourceTable
}

// ToolTaint merges the modules' taint tables; a tool two modules name is an error.
func (s *Set) ToolTaint() (agenttools.SourceTable, error) {
	ps, err := Capabilities[ToolTaintProvider](s)
	if err != nil {
		return nil, err
	}
	out := agenttools.SourceTable{}
	seen := owners{}
	for _, p := range ps {
		table := p.Value.ToolTaint()
		for _, name := range slices.Sorted(maps.Keys(table)) {
			if err := seen.claim("taint of tool", name, p.Module); err != nil {
				return nil, err
			}
			out[name] = table[name]
		}
	}
	return out, nil
}

// MailScope is what of a module is the owner's mail (list 6, §9.11), which a token or a caller
// without mail never sees: its tools that only tokens with allow_mail are served, the River job
// kinds system_status hides and retry_jobs refuses for them, and the record kinds that are mail
// (search_records leaves them out).
type MailScope struct {
	// Tools are tool names.
	Tools []string
	// JobKinds are job kinds, or kind prefixes ending in "." (every kind of a namespace).
	JobKinds []string
	// SubjectKinds are record kinds.
	SubjectKinds []string
}

// MailScopeProvider is a module that holds or reads the owner's mail.
type MailScopeProvider interface {
	MailScope() MailScope
}

// MailScope implements MailScopeProvider, so a legacy entry can supply one as it is.
func (m MailScope) MailScope() MailScope { return m }

// Job reports whether River job kind is mail: one of JobKinds or in one of their namespaces.
func (m MailScope) Job(kind string) bool {
	for _, k := range m.JobKinds {
		if kind == k || (strings.HasSuffix(k, ".") && strings.HasPrefix(kind, k)) {
			return true
		}
	}
	return false
}

// MailScope is the union of the modules' mail scopes, in module order. A tool, job kind or record
// kind two modules name is an error.
func (s *Set) MailScope() (MailScope, error) {
	ps, err := Capabilities[MailScopeProvider](s)
	if err != nil {
		return MailScope{}, err
	}
	var out MailScope
	tools, jobs, subjects := owners{}, owners{}, owners{}
	for _, p := range ps {
		ms := p.Value.MailScope()
		for _, part := range []struct {
			what string
			from []string
			seen owners
			to   *[]string
		}{
			{"mail tool", ms.Tools, tools, &out.Tools},
			{"mail job kind", ms.JobKinds, jobs, &out.JobKinds},
			{"mail record kind", ms.SubjectKinds, subjects, &out.SubjectKinds},
		} {
			for _, v := range part.from {
				if err := part.seen.claim(part.what, v, p.Module); err != nil {
					return MailScope{}, err
				}
				*part.to = append(*part.to, v)
			}
		}
	}
	return out, nil
}
