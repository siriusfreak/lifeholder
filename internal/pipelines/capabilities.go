package pipelines

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var (
	_ module.EventHandlerProvider = (*Module)(nil)
	_ SystemRulesProvider         = (*Module)(nil)
)

// EventHandlers implements module.EventHandlerProvider: the rules engine (Handler).
func (m *Module) EventHandlers() []events.Handler { return []events.Handler{m.Handler()} }

// SubjectFactsProvider is a module whose records rule conditions read fields of (ADR 0002 list 12):
// one provider per subject kind (`shipment.status`). It is declared here, not in
// sdk/module, because SubjectFacts is this module's type; the composition root
// collects it with module.Capabilities and hands the result to UseFacts before Bind.
type SubjectFactsProvider interface {
	SubjectFacts() []SubjectFacts
}

// Facts supplies SubjectFactsProvider in a module.Legacy entry: the composition root builds the
// facts of modules that cannot import this package (shipments, finance) with adapters of its own.
type Facts []SubjectFacts

// SubjectFacts implements SubjectFactsProvider.
func (f Facts) SubjectFacts() []SubjectFacts { return f }

// CollectFacts lists the providers' facts in module order; a subject kind two providers serve is an
// error naming both modules (the compiler would refuse it without saying whose they are).
func CollectFacts(ps []module.Provided[SubjectFactsProvider]) ([]SubjectFacts, error) {
	var out []SubjectFacts
	owner := map[string]string{}
	for _, p := range ps {
		for _, f := range p.Value.SubjectFacts() {
			if f == nil {
				return nil, fmt.Errorf("module %s: nil subject facts", p.Module)
			}
			k := f.SubjectKind()
			if prev, dup := owner[k]; dup {
				return nil, fmt.Errorf("module %s: subject facts of %q are already module %s's", p.Module, k, prev)
			}
			owner[k] = p.Module
			out = append(out, f)
		}
	}
	return out, nil
}

// UseFacts adds facts providers collected after New (the modules that provide them are built after
// this one); call it before Bind.
func (m *Module) UseFacts(facts ...SubjectFacts) { m.deps.Facts = append(m.deps.Facts, facts...) }

// SystemRulesProvider is a module that seeds built-in rules for every member (ADR 0002 list 13).
// Declared here for the same reason as SubjectFactsProvider; the root collects it with
// module.Capabilities and CollectRules and hands the result to UseSystemRules before Bind.
type SystemRulesProvider interface {
	SystemRules() []SystemRule
}

// SystemRules implements SystemRulesProvider: the built-in rules of this package (SystemRules, the
// bank feed guard's included). They name other modules' events and the to-dos they become; a rule
// whose events or facts are not wired is skipped at Bind.
func (*Module) SystemRules() []SystemRule { return SystemRules }

// CollectRules lists the providers' rules in module order; a key two rules share is an error naming
// both modules (seeding keys rules by it).
func CollectRules(ps []module.Provided[SystemRulesProvider]) ([]SystemRule, error) {
	out := []SystemRule{} // collected nothing: seed nothing (UseSystemRules)
	owner := map[string]string{}
	for _, p := range ps {
		for _, r := range p.Value.SystemRules() {
			if r.Key == "" || r.Draft == nil {
				return nil, fmt.Errorf("module %s: built-in rule %q without a key or a draft", p.Module, r.Key)
			}
			if prev, dup := owner[r.Key]; dup {
				return nil, fmt.Errorf("module %s: built-in rule %q is already module %s's", p.Module, r.Key, prev)
			}
			owner[r.Key] = p.Module
			out = append(out, r)
		}
	}
	return out, nil
}

// UseSystemRules sets the built-in rules Bind picks the usable ones from (collected from every
// module); without it Bind uses this package's SystemRules. Call it before Bind.
func (m *Module) UseSystemRules(rules []SystemRule) { m.rules = rules }
