package comments

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// SetSubjectKind is the open value set of what a comment thread is about (ADR 0002 §3, list 25):
// a record kind of the composition; the database checks only its shape. A thread also needs its
// record's visibility from lh_comment_subject_vis(), which knows transactions, documents and
// subscriptions (ValidKind): a unit's record kind becomes commentable when that function learns it.
const SetSubjectKind = "comment_threads.subject_kind"

var (
	_ vocab.SetsProvider = (*Module)(nil)
	_ vocab.Provider     = (*Module)(nil)
	_ vocab.Consumer     = (*Module)(nil)
)

func vocabularySets() []vocab.Set {
	return []vocab.Set{{Name: SetSubjectKind, Shape: vocab.ShapeKind, RecordKinds: true,
		Columns: []vocab.Column{{Table: "comment_threads", Column: "subject_kind"}},
		Doc:     "the record kind a comment thread is about (comments copy their thread's)"}}
}

// vocabulary is empty: the set's keys are the composition's record kinds.
func vocabulary() []vocab.Entry { return nil }

func newVocab() *vocab.Holder { return vocab.NewHolder("comments", vocabularySets(), vocabulary()) }

// VocabularySets implements vocab.SetsProvider.
func (*Module) VocabularySets() []vocab.Set { return vocabularySets() }

// Vocabulary implements vocab.Provider (no keys of its own).
func (*Module) Vocabulary() []vocab.Entry { return vocabulary() }

// UseVocabulary implements vocab.Consumer: the composition's record kinds and their rules.
func (m *Module) UseVocabulary(r *vocab.Registry) { m.svc.vocab.UseVocabulary(r) }

// checkSubject refuses a thread on a kind the composition does not declare, and a household thread
// on a private-only kind (ADR 0002 §5a): the shared writers' rule for every unit's kinds.
func (s *Service) checkSubject(kind string, vis scope.Visibility) error {
	if err := s.vocab.CheckKind(kind); err != nil {
		return fmt.Errorf("%w: kind: %w", ErrInvalid, err)
	}
	if err := s.vocab.CheckVisibility(kind, vis); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}
