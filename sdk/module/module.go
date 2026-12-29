// Package module defines the contract every bounded context implements (ARCHITECTURE.md §9.7) and
// the composition helper server uses to collect routes, jobs, event kinds, actions, agent
// tools, chunkers and resolvers from all modules without knowing any of them.
//
// Stability: experimental
package module

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sync"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Module is one bounded context. main.go lists modules; nothing else knows about all of them.
//
// Jobs returns an error (the §9.7 sketch has none) because jobs.AddWorker reports duplicate kinds
// as an error instead of River's panic, and a wiring bug should stop startup with a message.
type Module interface {
	// Name is the module id, also its API prefix: routes live under /api/<Name>.
	Name() string
	// Routes mounts the module's handlers under /api/<Name> on mux. Set.Mount passes the API mux,
	// which already sits behind auth and CSRF, and an empty mw; tests may pass any mux and chain.
	// Modules wrap their handlers with mw plus their own extras (body limits).
	Routes(mux *http.ServeMux, mw httpx.Chain)
	// RPC registers the module's Connect services: UI services on s.Public (mounted next to /api,
	// behind the same chain), *AgentService tools on s.Agent (in-process only, never on HTTP).
	RPC(s *rpc.Servers)
	// Jobs registers River workers and periodic jobs.
	Jobs(r jobs.Registry) error
	// EventKinds declares every event kind the module publishes; undeclared kinds fail Publish.
	EventKinds() []events.KindSpec
	// Actions are the mutations rules, chat and the agent may propose.
	Actions() []actions.Action
	// Tools are the module's agent tools.
	Tools() []agenttools.Tool
	// Chunkers make the module's records searchable.
	Chunkers() []index.Chunker
	// Resolvers turn the module's record ids into citations.
	Resolvers() []refs.Resolver
	// Start runs once after migrations and before serving (seeding, warm-up). It must return
	// promptly; long-running loops start goroutines bound to ctx.
	Start(ctx context.Context) error
}

// Base gives a module empty defaults for everything except Name and Routes, so a module only
// writes the parts it has. Embed it by value.
type Base struct{}

// RPC implements Module with no Connect services.
func (Base) RPC(*rpc.Servers) {}

// Jobs implements Module with no jobs.
func (Base) Jobs(jobs.Registry) error { return nil }

// EventKinds implements Module with no events.
func (Base) EventKinds() []events.KindSpec { return nil }

// Actions implements Module with no actions.
func (Base) Actions() []actions.Action { return nil }

// Tools implements Module with no tools.
func (Base) Tools() []agenttools.Tool { return nil }

// Chunkers implements Module with no chunkers.
func (Base) Chunkers() []index.Chunker { return nil }

// Resolvers implements Module with no resolvers.
func (Base) Resolvers() []refs.Resolver { return nil }

// Start implements Module with nothing to start.
func (Base) Start(context.Context) error { return nil }

// Triggers implements TriggerProvider with no on-demand runs.
func (Base) Triggers() []jobctl.Trigger { return nil }

// TriggerProvider is the optional part of a Module that offers on-demand runs (§9.67): each a use
// case of the module that queues the caller's own scoped jobs.
type TriggerProvider interface {
	Triggers() []jobctl.Trigger
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// Set is the validated list of modules plus the registries built from their contributions.
type Set struct {
	mods []Module
	// legacy are the capabilities the composition root supplies for modules (Supply); legacyRead
	// marks the entries a collector has read (CheckSupplied), under legacyMu.
	legacy     []Legacy
	legacyMu   sync.Mutex
	legacyRead []bool
}

// NewSet validates module names (lower-case, unique). Order is kept: Start and Routes run in it.
func NewSet(mods ...Module) (*Set, error) {
	seen := map[string]bool{}
	for _, m := range mods {
		if m == nil {
			return nil, errors.New("module: nil module")
		}
		n := m.Name()
		if !namePattern.MatchString(n) {
			return nil, fmt.Errorf("module: invalid name %q", n)
		}
		if seen[n] {
			return nil, fmt.Errorf("module: duplicate name %q", n)
		}
		seen[n] = true
	}
	return &Set{mods: slices.Clone(mods)}, nil
}

// Names lists the modules in order.
func (s *Set) Names() []string {
	out := make([]string, len(s.mods))
	for i, m := range s.mods {
		out[i] = m.Name()
	}
	return out
}

// Modules returns the modules in order.
func (s *Set) Modules() []Module { return slices.Clone(s.mods) }

// EventCatalog builds the catalog of all declared kinds plus platform ones (extra). A kind must
// start with its module name, so two modules cannot claim each other's namespace by accident;
// platform kinds in extra are exempt.
func (s *Set) EventCatalog(extra ...events.KindSpec) (*events.Catalog, error) {
	specs := slices.Clone(extra)
	for _, m := range s.mods {
		for _, k := range m.EventKinds() {
			if !ownsKind(m.Name(), k.Kind) {
				return nil, fmt.Errorf("module %s: event kind %q outside its namespace", m.Name(), k.Kind)
			}
			specs = append(specs, k)
		}
	}
	return events.NewCatalog(specs...)
}

// ownsKind accepts "documents.x" and the singular "document.x" for module "documents": event
// kinds name the subject (document.created), module names the context.
func ownsKind(module, kind string) bool {
	for _, prefix := range []string{module + ".", singular(module) + "."} {
		if len(kind) > len(prefix) && kind[:len(prefix)] == prefix {
			return true
		}
	}
	return false
}

func singular(s string) string {
	if len(s) > 1 && s[len(s)-1] == 's' {
		return s[:len(s)-1]
	}
	return s
}

// ActionRegistry collects every module's actions.
func (s *Set) ActionRegistry(extra ...actions.Action) (*actions.Registry, error) {
	all := slices.Clone(extra)
	for _, m := range s.mods {
		all = append(all, m.Actions()...)
	}
	return actions.NewRegistry(all...)
}

// ToolRegistry collects every module's agent tools, plus extra (the tools generated from proto).
func (s *Set) ToolRegistry(extra ...agenttools.Tool) (*agenttools.Registry, error) {
	all := slices.Clone(extra)
	for _, m := range s.mods {
		all = append(all, m.Tools()...)
	}
	return agenttools.NewRegistry(all...)
}

// Triggers collects every module's on-demand runs into the allow-list run_job serves.
func (s *Set) Triggers(extra ...jobctl.Trigger) (*jobctl.Set, error) {
	all := slices.Clone(extra)
	for _, m := range s.mods {
		if tp, ok := m.(TriggerProvider); ok {
			all = append(all, tp.Triggers()...)
		}
	}
	return jobctl.NewSet(all...)
}

// RefRegistry collects every module's resolvers.
func (s *Set) RefRegistry() (*refs.Registry, error) {
	var all []refs.Resolver
	for _, m := range s.mods {
		all = append(all, m.Resolvers()...)
	}
	return refs.NewRegistry(all...)
}

// Chunkers indexes every module's chunkers by subject kind; two for one kind is a wiring bug.
func (s *Set) Chunkers() (map[string]index.Chunker, error) {
	out := map[string]index.Chunker{}
	for _, m := range s.mods {
		for _, c := range m.Chunkers() {
			if _, dup := out[c.SubjectKind()]; dup {
				return nil, fmt.Errorf("module %s: second chunker for %q", m.Name(), c.SubjectKind())
			}
			out[c.SubjectKind()] = c
		}
	}
	return out, nil
}

// RegisterJobs lets every module add its workers.
func (s *Set) RegisterJobs(r jobs.Registry) error {
	for _, m := range s.mods {
		if err := m.Jobs(r); err != nil {
			return fmt.Errorf("module %s: jobs: %w", m.Name(), err)
		}
	}
	return nil
}

// Mount puts every module's routes on one API mux and mounts that at /api/ on mux behind mw.
// The chain therefore runs before any generated wrapper binds path or query parameters: an
// unauthenticated request gets 401, never a binder's 400 that maps the API for an outsider.
// More specific routes registered on mux directly (the SSE stream, actions) still win.
func (s *Set) Mount(mux *http.ServeMux, mw httpx.Chain) {
	apiMux := http.NewServeMux()
	for _, m := range s.mods {
		m.Routes(apiMux, nil)
	}
	apiMux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "not_found", "")
	}))
	mux.Handle("/api/", mw.Then(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiMux.ServeHTTP(w, r)
		if r.Pattern != "/" {
			// The outer mux only knows "/api/"; metrics, spans and logs want the module route.
			observability.SetRoute(r.Context(), r.Pattern)
		}
	})))
}

// RegisterRPC lets every module register its Connect services on s, in module order. connect
// panics on a procedure registered twice; that wiring bug comes back as an error naming the module.
func (s *Set) RegisterRPC(servers *rpc.Servers) error {
	for _, m := range s.mods {
		if err := registerRPC(m, servers); err != nil {
			return err
		}
	}
	return nil
}

func registerRPC(m Module, servers *rpc.Servers) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("module %s: rpc: %v", m.Name(), p)
		}
	}()
	m.RPC(servers)
	return nil
}

// Start starts the modules in order and stops at the first failure.
func (s *Set) Start(ctx context.Context) error {
	for _, m := range s.mods {
		if err := m.Start(ctx); err != nil {
			return fmt.Errorf("module %s: start: %w", m.Name(), err)
		}
	}
	return nil
}
