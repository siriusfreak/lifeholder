package plugin

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Capability is one thing a unit implements and its manifest declares (ADR 0001 §2). The host
// compares the declared list with what the unit's module and definition really implement and
// refuses to start on a difference in either direction (CheckCapabilities).
type Capability string

const (
	CapRPC            Capability = "rpc"             // Connect services (module.RPC)
	CapJobs           Capability = "jobs"            // River workers or periodic jobs (module.Jobs)
	CapEventKinds     Capability = "event_kinds"     // events it publishes (module.EventKinds)
	CapEventHandlers  Capability = "event_handlers"  // in-process consumers (module.EventHandlerProvider)
	CapActions        Capability = "actions"         // proposable mutations (module.Actions)
	CapTools          Capability = "tools"           // hand-written agent tools (module.Tools)
	CapGeneratedTools Capability = "generated_tools" // proto agent tools (module.GeneratedToolsProvider)
	CapToolTaint      Capability = "tool_taint"      // what its tools' results carry (module.ToolTaintProvider)
	CapChunkers       Capability = "chunkers"        // search chunkers (module.Chunkers)
	CapResolvers      Capability = "resolvers"       // record citations (module.Resolvers)
	CapTriggers       Capability = "triggers"        // on-demand runs (module.TriggerProvider)
	CapHealthSources  Capability = "health_sources"  // syshealth sources (module.HealthSourcesProvider)
	CapVocabulary     Capability = "vocabulary"      // open value sets and keys (vocab.Provider, vocab.SetsProvider)
	CapRecordKinds    Capability = "record_kinds"    // record kinds (refs.RecordKindsProvider)
	CapErrorReasons   Capability = "error_reasons"   // error reasons (apperr.ErrorReasonsProvider)
	CapDerived        Capability = "derived"         // derived-record followers (module.DerivedProvider)
	CapHistoryKinds   Capability = "history_kinds"   // imports in the history (module.HistoryKindsProvider)
	CapMigrations     Capability = "migrations"      // its own ledger (Def.Migrations, ADR 0003)
	CapExport         Capability = "export"          // an export part (export.Part contribution)
	CapCallbackRoutes Capability = "callback_routes" // provider redirects (CallbackRoutesProvider, ADR 0001 §9)
	CapMessages       Capability = "messages"        // its own locale catalogue (Def.Locales, ADR 0009)
	CapMail           Capability = "mail"            // reads the owner's mail (module.MailScopeProvider, mail:read:self)
)

// Capabilities are the known capabilities, in the order the reference lists them.
var Capabilities = []Capability{CapRPC, CapJobs, CapEventKinds, CapEventHandlers, CapActions, CapTools,
	CapGeneratedTools, CapToolTaint, CapChunkers, CapResolvers, CapTriggers, CapHealthSources, CapVocabulary,
	CapRecordKinds, CapErrorReasons, CapDerived, CapHistoryKinds, CapMigrations, CapExport, CapCallbackRoutes,
	CapMessages, CapMail}

func joinCaps(cs []Capability) string {
	s := make([]string, len(cs))
	for i, c := range cs {
		s[i] = string(c)
	}
	return strings.Join(s, ", ")
}

// MailReadScope is the token scope of the owner's mail; only a unit with CapMail may use it.
const MailReadScope = "mail:read:self"

// Implemented is what a unit really implements: Inspect fills it from the module, the composition
// root adds what only it sees (the definition's ledger and locales, export contributions).
type Implemented struct {
	Caps map[Capability]bool
	// Forbidden are the module's parts a plugin may not have (plugins are RPC-only, ADR 0001 §9):
	// public, hand-written /api and multipart routes.
	Forbidden []string
}

// Set marks c implemented (or not).
func (im *Implemented) Set(c Capability, on bool) {
	if im.Caps == nil {
		im.Caps = map[Capability]bool{}
	}
	if on {
		im.Caps[c] = true
	}
}

// jobCounter is a jobs.Registry that counts what a module registers.
type jobCounter struct {
	workers  *river.Workers
	used     int
	periodic int
}

func (c *jobCounter) Workers() *river.Workers        { c.used++; return c.workers }
func (c *jobCounter) AddPeriodic(*river.PeriodicJob) { c.periodic++ }

// Inspect reports what module m implements, by registering it into empty registries: a part that
// registers nothing (an empty list, a Base default) is not implemented.
func Inspect(m module.Module) (Implemented, error) {
	var im Implemented
	s, err := rpc.New(rpc.Config{})
	if err != nil {
		return im, err
	}
	m.RPC(s)
	rpcs := 0
	for range s.Public.Specs() {
		rpcs++
	}
	for range s.Agent.Specs() {
		rpcs++
	}
	im.Set(CapRPC, rpcs > 0)
	jc := &jobCounter{workers: river.NewWorkers()}
	if err := m.Jobs(jc); err != nil {
		return im, fmt.Errorf("unit %s: jobs: %w", m.Name(), err)
	}
	im.Set(CapJobs, jc.used+jc.periodic > 0)
	im.Set(CapEventKinds, len(m.EventKinds()) > 0)
	im.Set(CapActions, len(m.Actions()) > 0)
	im.Set(CapTools, len(m.Tools()) > 0)
	im.Set(CapChunkers, len(m.Chunkers()) > 0)
	im.Set(CapResolvers, len(m.Resolvers()) > 0)
	if p, ok := m.(module.TriggerProvider); ok {
		im.Set(CapTriggers, len(p.Triggers()) > 0)
	}
	if p, ok := m.(module.EventHandlerProvider); ok {
		im.Set(CapEventHandlers, len(p.EventHandlers()) > 0)
	}
	if p, ok := m.(module.GeneratedToolsProvider); ok {
		im.Set(CapGeneratedTools, len(p.AgentScopes()) > 0)
		for _, scopes := range p.AgentScopes() {
			im.Set(CapMail, slices.Contains(scopes, MailReadScope))
		}
	}
	if p, ok := m.(module.ToolTaintProvider); ok {
		im.Set(CapToolTaint, len(p.ToolTaint()) > 0)
	}
	if p, ok := m.(module.HealthSourcesProvider); ok {
		im.Set(CapHealthSources, len(p.HealthSources()) > 0)
	}
	if p, ok := m.(vocab.Provider); ok {
		im.Set(CapVocabulary, len(p.Vocabulary()) > 0)
	}
	if p, ok := m.(vocab.SetsProvider); ok {
		im.Set(CapVocabulary, len(p.VocabularySets()) > 0)
	}
	if p, ok := m.(refs.RecordKindsProvider); ok {
		im.Set(CapRecordKinds, len(p.RecordKinds()) > 0)
	}
	if p, ok := m.(apperr.ErrorReasonsProvider); ok {
		im.Set(CapErrorReasons, len(p.ErrorReasons()) > 0)
	}
	if p, ok := m.(module.DerivedProvider); ok {
		d := p.Derived()
		im.Set(CapDerived, len(d.Documents)+len(d.Transactions)+len(d.Mail)+len(d.Extractions) > 0)
	}
	if p, ok := m.(module.HistoryKindsProvider); ok {
		im.Set(CapHistoryKinds, len(p.RPCHistoryKinds()) > 0)
	}
	if p, ok := m.(module.MailScopeProvider); ok {
		ms := p.MailScope()
		im.Set(CapMail, len(ms.Tools)+len(ms.JobKinds)+len(ms.SubjectKinds) > 0)
	}
	if p, ok := m.(CallbackRoutesProvider); ok {
		im.Set(CapCallbackRoutes, len(p.CallbackRoutes()) > 0)
	}
	if _, ok := m.(module.PublicRouter); ok {
		im.Forbidden = append(im.Forbidden, "public routes (module.PublicRouter)")
	}
	if _, ok := m.(module.APIRouter); ok {
		im.Forbidden = append(im.Forbidden, "hand-written /api routes (module.APIRouter)")
	}
	if _, ok := m.(module.MultipartRoutes); ok {
		im.Forbidden = append(im.Forbidden, "multipart routes (module.MultipartRoutes; files arrive through POST /api/uploads)")
	}
	return im, nil
}

// CheckCapabilities compares the manifest's capabilities with what the unit implements: a
// capability declared but not implemented, implemented but not declared, or a part a plugin may
// not have stops the start, naming the unit (ADR 0001 §2: the manifest cannot drift from the code).
func CheckCapabilities(m Manifest, im Implemented) error {
	var errs []error
	for _, c := range Capabilities {
		declared, has := m.Has(c), im.Caps[c]
		switch {
		case declared && !has:
			errs = append(errs, fmt.Errorf("declares %s, which it does not implement", c))
		case has && !declared:
			errs = append(errs, fmt.Errorf("implements %s, which its manifest does not declare", c))
		}
	}
	if m.Kind == KindPlugin {
		for _, f := range im.Forbidden {
			errs = append(errs, fmt.Errorf("a plugin has no %s", f))
		}
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("unit %s: its manifest (%s) and its code differ: %w", m.ID, FileName, err)
	}
	return nil
}
