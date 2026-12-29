package server

import (
	"errors"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// recordKinds is the record kinds of the composition (ADR 0002 §4, list 8): the core's and those
// the modules declare (refs.RecordKindsProvider), checked against the kinds their resolvers serve.
// A kind without a RecordKind value that its resolving module does not declare, a declared kind
// nobody resolves, or a kind two modules declare stops the start. The set is published as a port
// for the shared writers that check what they store (KindSet.Check, PrivateOnly; F5).
func recordKinds(set *module.Set) (*refs.KindSet, error) {
	provided, err := module.Capabilities[refs.RecordKindsProvider](set)
	if err != nil {
		return nil, err
	}
	declared := make([]refs.Declared, 0, len(provided))
	for _, p := range provided {
		declared = append(declared, refs.Declared{Unit: p.Module, Kinds: p.Value.RecordKinds()})
	}
	kinds, err := refs.NewKindSet(declared...)
	if err != nil {
		return nil, err
	}
	resolvedBy := map[string]string{}
	for _, m := range set.Modules() {
		for _, r := range m.Resolvers() {
			resolvedBy[r.SubjectKind()] = m.Name()
		}
	}
	if err := kinds.CheckResolved(resolvedBy); err != nil {
		return nil, err
	}
	return kinds, nil
}

// checkErrorReasons checks the error reasons the modules declare (apperr.ErrorReasonsProvider,
// ADR 0002 §4): each in its module's own namespace and declared once. None declares any yet.
func checkErrorReasons(set *module.Set) error {
	provided, err := module.Capabilities[apperr.ErrorReasonsProvider](set)
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range provided {
		errs = append(errs, apperr.CheckReasons(p.Module, p.Value.ErrorReasons()))
	}
	return errors.Join(errs...)
}

// vocabulary is the composition's registry of open value sets (ADR 0002 §3-4): the sets the
// modules declare (vocab.SetsProvider) and the keys they register (vocab.Provider), one declaration
// per module in module order, over the composition's record kinds. A set, column or key declared
// twice, a key of the wrong shape or outside its unit's namespace stops the start.
func vocabulary(set *module.Set, kinds *refs.KindSet) (*vocab.Registry, error) {
	sets, err := module.Capabilities[vocab.SetsProvider](set)
	if err != nil {
		return nil, err
	}
	keys, err := module.Capabilities[vocab.Provider](set)
	if err != nil {
		return nil, err
	}
	byModule := map[string]*vocab.Declared{}
	for _, p := range sets {
		byModule[p.Module] = &vocab.Declared{Unit: p.Module, Sets: p.Value.VocabularySets()}
	}
	for _, p := range keys {
		d := byModule[p.Module]
		if d == nil {
			d = &vocab.Declared{Unit: p.Module}
			byModule[p.Module] = d
		}
		d.Entries = p.Value.Vocabulary()
	}
	declared := make([]vocab.Declared, 0, len(byModule))
	for _, name := range set.Names() {
		if d := byModule[name]; d != nil {
			declared = append(declared, *d)
		}
	}
	return vocab.New(kinds, declared...)
}

// useVocabulary hands the registry to every module that checks what it writes against it
// (vocab.Consumer); until then each checks against its own values.
func useVocabulary(set *module.Set, reg *vocab.Registry) {
	for _, m := range set.Modules() {
		if c, ok := m.(vocab.Consumer); ok {
			c.UseVocabulary(reg)
		}
	}
}
