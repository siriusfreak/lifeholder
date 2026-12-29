package notify

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{{Name: SetChannelKind, Shape: vocab.ShapeName,
		Columns: []vocab.Column{{Table: "notify_channels", Column: "kind"}},
		Doc:     "where a member's pushes go: the unit id of a channel plugin (ntfy, webhook)"}}
}

func newVocab() *vocab.Holder { return vocab.NewHolder("notify", vocabularySets(), nil) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// UseVocabulary implements vocab.Consumer.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkKind refuses a channel kind no unit registers (ErrInvalid wrapping vocab.ErrUnknown).
func (s *Service) checkKind(k ChannelKind) error {
	if err := s.vocab.Check(SetChannelKind, string(k)); err != nil {
		return fmt.Errorf("%w: kind: %w", ErrInvalid, err)
	}
	return nil
}
