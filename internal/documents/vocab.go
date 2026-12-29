package documents

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// SetSource is the open value set of where a document came from (ADR 0002 §3): an upload, the
// owner's Gmail or Drive, a broker's statement, or a plugin that imports files. The same names
// fill a scan profile's sources. The database checks only the shape.
const SetSource = "documents.source"

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{{Name: SetSource, Shape: vocab.ShapeName,
		Columns: []vocab.Column{{Table: "documents", Column: "source"},
			{Table: "document_scan_profiles", Column: "sources", Array: true}},
		Doc: "where a document came from: upload, gmail, drive, broker, or an importing plugin's unit id"}}
}

func vocabulary() []vocab.Entry {
	return vocab.Values(SetSource, string(SourceUpload), string(SourceGmail), string(SourceDrive), string(SourceBroker))
}

func newVocab() *vocab.Holder { return vocab.NewHolder("documents", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider: today's sources.
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// knownSource reports whether a document may have source src.
func (s *Service) knownSource(src Source) bool { return s.vocab.Known(SetSource, string(src)) }

// checkSource refuses a source no unit registers (ErrInvalid wrapping vocab.ErrUnknown).
func (s *Service) checkSource(src Source) error {
	if err := s.vocab.Check(SetSource, string(src)); err != nil {
		return fmt.Errorf("%w: source: %w", ErrInvalid, err)
	}
	return nil
}
