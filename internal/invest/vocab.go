package invest

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	set := func(name, table, column, doc string) vocab.Set {
		return vocab.Set{Name: name, Shape: vocab.ShapeName, Columns: []vocab.Column{{Table: table, Column: column}}, Doc: doc}
	}
	return []vocab.Set{
		set(SetBroker, "broker_accounts", "broker", "a depot's broker: a broker plugin's unit id, or one the core imports"),
		set(SetImportSource, "broker_imports", "source", "the format an import read (a Flex query, a CSV export, a statement PDF)"),
		set(SetEventSource, "broker_events", "source", "where a depot event came from: an import's format, or manual"),
		set(SetPriceSource, "instrument_prices", "source", "where a price came from: an import's format, or manual"),
	}
}

func vocabulary() []vocab.Entry {
	out := vocab.Values(SetBroker, string(BrokerOther))
	out = append(out, vocab.Values(SetImportSource, string(SourcePDF))...)
	out = append(out, vocab.Values(SetEventSource, string(SourcePDF), string(SourceManual))...)
	return append(out, vocab.Values(SetPriceSource, string(SourceManual))...)
}

func newVocab() *vocab.Holder { return vocab.NewHolder("invest", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: the core's broker and sources.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkBroker refuses a broker no unit registers (ErrInvalid wrapping vocab.ErrUnknown).
func (s *Service) checkBroker(b Broker) error {
	if err := s.vocab.Check(SetBroker, string(b)); err != nil {
		return fmt.Errorf("%w: broker: %w", ErrInvalid, err)
	}
	return nil
}
