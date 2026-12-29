package module

import (
	"errors"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// Capabilities (ADR 0002 §1) are the optional parts of a Module the platform collects: an interface
// next to Module, found by type assertion as TriggerProvider is, so a module that gains one changes
// no other module and no list in the composition root. Each collector below reads one closed list
// of the composition root (ADR 0002's numbering) from the modules in module order and refuses a
// duplicate naming both modules (ADR 0002 §6).
//
// What another module needs (derived-record hooks of one module's records, notification subjects,
// export parts) is a contribution to that module's extension point instead (ADR 0001 §4); the
// collectors here take the platform's side only.

// Provided is one implementation of capability T: the module it belongs to and the value.
type Provided[T any] struct {
	Module string
	Value  T
}

// Capabilities lists every implementation of capability T, in module order: the module itself when
// it implements T, else the legacy entry the composition root supplied for it (Set.Supply,
// legacy_lists.go). A module has at most one: one that implements T and still has a legacy entry
// for it is a wiring error, so moving a capability into its package cannot leave the root's entry
// behind unnoticed.
//
// The platform-typed lists have collectors of their own (EventHandlers, MultipartPrefixes, ...);
// a module's extension point whose types the platform cannot import (the pipelines' subject facts
// and system rules) is collected with Capabilities in the composition root.
func Capabilities[T any](s *Set) ([]Provided[T], error) {
	var out []Provided[T]
	for _, m := range s.mods {
		name, have := m.Name(), false
		if v, ok := any(m).(T); ok {
			out, have = append(out, Provided[T]{Module: name, Value: v}), true
		}
		for i, l := range s.legacy {
			v, ok := l.Value.(T)
			if !ok || l.Module != name {
				continue
			}
			if have {
				return nil, fmt.Errorf("module %s: %s is supplied twice (by the module and a legacy entry, or by two legacy "+
					"entries); delete the composition root's entry once the module implements it", name, capabilityName[T]())
			}
			out, have = append(out, Provided[T]{Module: name, Value: v}), true
			s.markRead(i)
		}
	}
	return out, nil
}

// markRead records that a collector read legacy entry i (CheckSupplied).
func (s *Set) markRead(i int) {
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	s.legacyRead[i] = true
}

// CheckSupplied reports the legacy entries no collector has read: a value that implements none of
// the capabilities the composition collects (a bare follower or handler instead of module.Derived
// or module.Handlers, say) would otherwise be dropped without a word, and some lists, such as the
// derived-record followers, are in no golden. Call it once every collector has run (newApp, after
// the routes are mounted).
func (s *Set) CheckSupplied() error {
	s.legacyMu.Lock()
	defer s.legacyMu.Unlock()
	var errs []error
	for i, l := range s.legacy {
		if !s.legacyRead[i] {
			errs = append(errs, fmt.Errorf("module %s: legacy entry %T is no capability any collector read", l.Module, l.Value))
		}
	}
	return errors.Join(errs...)
}

// capabilityName is T's name for messages ("module.EventHandlerProvider").
func capabilityName[T any]() string { return reflect.TypeFor[T]().String() }

// Supply adds the composition root's legacy entries (legacy_lists.go): capabilities it supplies on
// behalf of modules whose packages do not implement them yet. Call it right after NewSet, before
// any collector. Every entry names a module of the set and carries a value; one that no collector
// reads is refused by CheckSupplied.
func (s *Set) Supply(entries ...Legacy) error {
	names := s.Names()
	for _, l := range entries {
		if !slices.Contains(names, l.Module) {
			return fmt.Errorf("module: legacy entry for %q, which is not in the set", l.Module)
		}
		if l.Value == nil {
			return fmt.Errorf("module %s: legacy entry without a value", l.Module)
		}
		s.legacyMu.Lock()
		s.legacy, s.legacyRead = append(s.legacy, l), append(s.legacyRead, false)
		s.legacyMu.Unlock()
	}
	return nil
}

// owners remembers which module registered a key first, for the duplicate errors.
type owners map[string]string

// claim records key for module, or reports the module that already has it.
func (o owners) claim(what, key, module string) error {
	if prev, ok := o[key]; ok {
		if prev == module {
			return fmt.Errorf("module %s: %s %q registered twice", module, what, key)
		}
		return fmt.Errorf("module %s: %s %q is already module %s's", module, what, key, prev)
	}
	o[key] = module
	return nil
}

// EventHandlerProvider is a module with in-process consumers of the events the dispatcher hands out
// (ADR 0002 list 2). A handler must be idempotent (events.Handler).
type EventHandlerProvider interface {
	EventHandlers() []events.Handler
}

// EventHandlers collects the dispatcher's handlers in module order. A nil handler is left out (a
// module whose handler has nothing to do in this composition); two handlers of one name are a
// wiring error naming both modules, since the dispatcher would run it twice for every event.
func (s *Set) EventHandlers() ([]events.Handler, error) {
	ps, err := Capabilities[EventHandlerProvider](s)
	if err != nil {
		return nil, err
	}
	var out []events.Handler
	seen := owners{}
	for _, p := range ps {
		for _, h := range p.Value.EventHandlers() {
			if h == nil {
				continue
			}
			if err := seen.claim("event handler", h.Name(), p.Module); err != nil {
				return nil, err
			}
			out = append(out, h)
		}
	}
	return out, nil
}

// PublicRouter is a module with session-less routes outside /api (list 3): calendar feeds, share
// links, the MCP OAuth metadata. They see no auth and no CSRF middleware; each route authorises
// its request itself.
type PublicRouter interface {
	PublicRoutes(mux *http.ServeMux)
}

// APIRouter is a module with hand-written routes under /api/<module> beside its Routes (list 3,
// legacy REST): chain is the session chain (auth, history, CSRF, idempotency), which the module
// wraps its handlers in itself because mux is the outer one.
type APIRouter interface {
	APIRoutes(mux *http.ServeMux, chain httpx.Chain)
}

// MountPublic mounts every module's public routes on mux, in module order. A pattern that
// conflicts with one already on mux is an error naming the module that brought it (net/http's
// message names both patterns), not a panic.
func (s *Set) MountPublic(mux *http.ServeMux) error {
	ps, err := Capabilities[PublicRouter](s)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if err := mountOnce(p.Module, "public routes", func() { p.Value.PublicRoutes(mux) }); err != nil {
			return err
		}
	}
	return nil
}

// MountAPI mounts every module's extra /api routes on mux behind chain, in module order; conflicts
// are errors as in MountPublic.
func (s *Set) MountAPI(mux *http.ServeMux, chain httpx.Chain) error {
	ps, err := Capabilities[APIRouter](s)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if err := mountOnce(p.Module, "api routes", func() { p.Value.APIRoutes(mux, chain) }); err != nil {
			return err
		}
	}
	return nil
}

// mountOnce runs mount and turns net/http's panic on a conflicting pattern into an error.
func mountOnce(module, what string, mount func()) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("module %s: %s: %v", module, what, p)
		}
	}()
	mount()
	return nil
}

// MultipartRoutes is a module whose legacy REST routes take multipart uploads (list 4): the CSRF
// middleware lets a multipart body through only under these path prefixes, every other unsafe
// request must send JSON. A prefix lies in the module's own /api/<module> tree. RPC-only units
// need none (ADR 0001 §9: files arrive through the generic upload endpoint).
type MultipartRoutes interface {
	MultipartPrefixes() []string
}

// MultipartPrefixes collects the modules' upload prefixes in module order. A prefix outside the
// module's /api/<module> tree, or one two modules claim, is an error.
func (s *Set) MultipartPrefixes() ([]string, error) {
	ps, err := Capabilities[MultipartRoutes](s)
	if err != nil {
		return nil, err
	}
	var out []string
	seen := owners{}
	for _, p := range ps {
		root := "/api/" + p.Module
		for _, prefix := range p.Value.MultipartPrefixes() {
			if prefix != root && !strings.HasPrefix(prefix, root+"/") {
				return nil, fmt.Errorf("module %s: multipart prefix %q outside %s", p.Module, prefix, root)
			}
			if err := seen.claim("multipart prefix", prefix, p.Module); err != nil {
				return nil, err
			}
			out = append(out, prefix)
		}
	}
	return out, nil
}

// HistoryKindsProvider is a module with Connect procedures whose writes the history attributes to
// another actor kind than the caller's (list 5): the statement and broker file imports, which the
// history reads as imports as it reads their REST routes (rpc.Config.HistoryKinds). A procedure
// lies in the module's own lifeholder.<module> package.
type HistoryKindsProvider interface {
	RPCHistoryKinds() map[string]history.Kind
}

// HistoryKinds merges the modules' history kinds. A procedure outside the module's proto package,
// or one two modules name, is an error.
func (s *Set) HistoryKinds() (map[string]history.Kind, error) {
	ps, err := Capabilities[HistoryKindsProvider](s)
	if err != nil {
		return nil, err
	}
	out := map[string]history.Kind{}
	seen := owners{}
	for _, p := range ps {
		pkg := "/lifeholder." + p.Module + "."
		kinds := p.Value.RPCHistoryKinds()
		for _, proc := range slices.Sorted(maps.Keys(kinds)) {
			if !strings.HasPrefix(proc, pkg) {
				return nil, fmt.Errorf("module %s: history kind of %s, a procedure outside %s*", p.Module, proc, pkg)
			}
			if err := seen.claim("history kind of procedure", proc, p.Module); err != nil {
				return nil, err
			}
			out[proc] = kinds[proc]
		}
	}
	return out, nil
}

// HealthSource is one source of system health (list 11): the River job kinds that are its syncs,
// how often one should succeed, and what kind of source it is.
type HealthSource struct {
	// Key names the source ("gmail", "bank"); the web labels it.
	Key string
	// Kinds are the job kinds whose outcomes are the source's health.
	Kinds []string
	// StaleAfter: a source whose last success is older is stale; 0 sets no expectation.
	StaleAfter time.Duration
	// Integration: an outside service, whose failures alert; the rest are internal jobs.
	Integration bool
	// PerMember: a member's own connection (their Gmail, bank, broker); its household-wide fan-out
	// jobs count as background jobs.
	PerMember bool
}

// HealthSourcesProvider is a module with sources of system health: its integrations' syncs and
// background work worth watching on its own.
type HealthSourcesProvider interface {
	HealthSources() []HealthSource
}

// HealthSources collects the modules' health sources in module order. A key or a job kind two
// sources name is an error.
func (s *Set) HealthSources() ([]HealthSource, error) {
	ps, err := Capabilities[HealthSourcesProvider](s)
	if err != nil {
		return nil, err
	}
	var out []HealthSource
	keys, kinds := owners{}, owners{}
	for _, p := range ps {
		for _, src := range p.Value.HealthSources() {
			if err := keys.claim("health source", src.Key, p.Module); err != nil {
				return nil, err
			}
			for _, k := range src.Kinds {
				if err := kinds.claim("job kind of a health source", k, p.Module); err != nil {
					return nil, err
				}
			}
			out = append(out, src)
		}
	}
	return out, nil
}

// OwnsJobKind reports whether River job kind belongs to module (ADR 0002 §2): it starts with
// "<module>.", as event kinds do, so two modules cannot run each other's jobs by accident. River
// hides the kinds a worker bundle holds, so the composed app's kinds are checked by a test
// (moduletest.CheckJobKinds) with a table of grandfathered exceptions.
func OwnsJobKind(module, kind string) bool {
	return len(kind) > len(module)+1 && strings.HasPrefix(kind, module+".")
}
