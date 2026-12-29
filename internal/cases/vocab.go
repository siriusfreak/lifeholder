package cases

import (
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// The open value sets of cases (ADR 0002 §3, list 25): a case's kind and what a case item points
// at. A pack's case kinds are namespaced ("nl:toeslagen"); an unprefixed kind is one of the
// module's. An item points at a note, at a record of the core kinds it always could
// (coreItemKinds), or at a record of a kind a pack or plugin declares (refs); the database checks
// only the shape.
const (
	SetKind     = "cases.kind"
	SetItemKind = "case_items.subject_kind"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{
		{Name: SetKind, Shape: vocab.ShapeNamespaced, Namespaced: true, Columns: []vocab.Column{{Table: "cases", Column: "kind"}},
			Doc: "what a case is about (its suggested steps); a pack's case kinds are namespaced"},
		{Name: SetItemKind, Shape: vocab.ShapeKind, RecordKinds: true,
			Columns: []vocab.Column{{Table: "case_items", Column: "subject_kind"}},
			Doc:     "what a case item points at: a note, or a record of a kind the composition declares"},
	}
}

func vocabulary() []vocab.Entry {
	keys := make([]string, len(Kinds))
	for i, k := range Kinds {
		keys[i] = string(k)
	}
	return append(vocab.Values(SetKind, keys...), vocab.Values(SetItemKind, ItemNote)...)
}

func newVocab() *vocab.Holder { return vocab.NewHolder("cases", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's case kinds and the note item.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer: the composition's case kinds and record kinds.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkKind refuses a case kind no unit registers.
func (s *Service) checkKind(k *Kind) error {
	if k == nil {
		return nil
	}
	if err := s.vocab.Check(SetKind, string(*k)); err != nil {
		return fmt.Errorf("%w: kind: %w", ErrInvalid, err)
	}
	return nil
}

// coreItemKinds are the core record kinds an item may point at, the six the closed CHECK listed
// besides the note. The agent's timeline knows where the text of each comes from (itemSource:
// mail, scan, statement), which decides what a token without mail access is shown, so the other
// core kinds (a shipment, a subscription, a payslip, ...) stay refused as before.
var coreItemKinds = []string{ItemDocument, ItemTransaction, ItemTask, ItemExtraction, ItemEmail, ItemDunning}

// knownItemKind reports whether an item may point at kind: a note, one of coreItemKinds, or a
// record kind a pack or plugin declares in the composition.
func (s *Service) knownItemKind(kind string) bool {
	if refs.IsCoreKind(kind) {
		return slices.Contains(coreItemKinds, kind)
	}
	return s.vocab.Known(SetItemKind, kind)
}

// privateOnly reports whether items of kind stay their owner's (ADR 0002 §5a): an email or a dunning
// letter (the database's own rules for them stay as the backstop), or a kind a unit declares
// PrivateOnly.
func (s *Service) privateOnly(kind string) bool {
	return kind == ItemEmail || kind == ItemDunning || s.vocab.Registry().PrivateOnly(kind)
}

// checkItemVisibility refuses a household item of a private-only kind, the shared writers' rule.
func (s *Service) checkItemVisibility(kind string, v scope.Visibility) error {
	if v == scope.Household && s.privateOnly(kind) {
		return fmt.Errorf("%w: %w", ErrInvalid, vocab.ErrPrivateOnly)
	}
	return nil
}
