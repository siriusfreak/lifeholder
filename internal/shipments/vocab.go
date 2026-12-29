package shipments

import (
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// SetCarrier is the open value set of a parcel's carrier (ADR 0002 §3): the nine carriers below
// are the module's, a carrier plugin adds its own (PostNL). The database checks only the shape.
const SetCarrier = "shipments.carrier"

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{{Name: SetCarrier, Shape: vocab.ShapeName,
		Columns: []vocab.Column{{Table: "shipments", Column: "carrier"}},
		Doc:     "a parcel's carrier: a carrier plugin's unit id, or one of the core's German carriers"}}
}

func vocabulary() []vocab.Entry {
	keys := make([]string, len(AllCarriers))
	for i, c := range AllCarriers {
		keys[i] = string(c)
	}
	return vocab.Values(SetCarrier, keys...)
}

func newVocab() *vocab.Holder { return vocab.NewHolder("shipments", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's carriers.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer: the writes check the composition's carriers.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkCarrier refuses a carrier no unit registers (ErrInvalid wrapping vocab.ErrUnknown).
func (s *Service) checkCarrier(c CarrierID) error {
	if err := s.vocab.Check(SetCarrier, string(c)); err != nil {
		return fmt.Errorf("%w: carrier: %w", ErrInvalid, err)
	}
	return nil
}

// KnownCarriers lists the carriers a parcel may have: the module's in their UI order, then the
// ones plugins add, by key.
func (s *Service) KnownCarriers() []CarrierID {
	out := slices.Clone(AllCarriers)
	for _, e := range s.vocab.Registry().Keys(SetCarrier) {
		if c := CarrierID(e.Key); !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}
