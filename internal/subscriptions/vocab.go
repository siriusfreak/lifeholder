package subscriptions

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// The open value sets of a subscription (ADR 0002 §3): its category and its tax mark. Both are
// namespaced: a pack writes "<pack>:<key>" ("nl:zorgverzekering"); an unprefixed value is one of the
// module's categories, or one of the German tax kinds stored before packs existed (vorsorge,
// werbungskosten), which is never rewritten. The database checks only the shape.
const (
	SetCategory = "subscriptions.category"
	SetTaxKind  = "subscriptions.tax_kind"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{
		{Name: SetCategory, Shape: vocab.ShapeNamespaced, Namespaced: true,
			Columns: []vocab.Column{{Table: "subscriptions", Column: "category"}},
			Doc:     "what a subscription is (rent, insurance, telecom, ...); a pack's categories are namespaced"},
		{Name: SetTaxKind, Shape: vocab.ShapeNamespaced, Namespaced: true,
			Columns: []vocab.Column{{Table: "subscriptions", Column: "tax_kind"}},
			Doc:     "which part of the tax return a subscription feeds; unprefixed = the legacy German kinds"},
	}
}

func vocabulary() []vocab.Entry {
	keys := make([]string, len(Categories))
	for i, c := range Categories {
		keys[i] = string(c)
	}
	return append(vocab.Values(SetCategory, keys...), vocab.Values(SetTaxKind, string(TaxVorsorge), string(TaxWerbungskosten))...)
}

func newVocab() *vocab.Holder {
	return vocab.NewHolder("subscriptions", vocabularySets(), vocabulary())
}

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's categories and tax kinds.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// knownCategory reports whether a write may store c.
func (s *Service) knownCategory(c Category) bool { return s.vocab.Known(SetCategory, string(c)) }

// checkPatch refuses a patch's category or tax kind no unit registers ("" clears the tax mark).
func (s *Service) checkPatch(p Patch) error {
	if p.Category != nil {
		if err := s.vocab.Check(SetCategory, string(*p.Category)); err != nil {
			return fmt.Errorf("%w: category: %w", ErrInvalid, err)
		}
	}
	if p.TaxKind != nil && *p.TaxKind != "" {
		if err := s.vocab.Check(SetTaxKind, string(*p.TaxKind)); err != nil {
			return fmt.Errorf("%w: tax kind: %w", ErrInvalid, err)
		}
	}
	return nil
}
