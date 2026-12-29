package comments

import (
	"errors"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The thread's subject kind is a record kind's shape in the database; the writer checks it against
// the composition's kinds and refuses a household thread on a private-only one.
func TestSubjectKindWrites(t *testing.T) {
	f := newFixture(t)
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	for _, k := range []string{KindTransaction, KindDocument, KindSubscription} {
		if err := f.svc.checkSubject(k, scope.Household); err != nil {
			t.Errorf("%s: %v", k, err)
		}
	}
	if err := f.svc.checkSubject("toeslag_letter", scope.Private); !errors.Is(err, vocab.ErrUnknown) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("undeclared kind: %v", err)
	}
	kinds, err := refs.NewKindSet(refs.Declared{Unit: "nltoeslagen", Kinds: []refs.KindSpec{{Name: "toeslag_letter", PrivateOnly: true}}})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := vocab.New(kinds, vocabtest.Owner("comments", &Module{}))
	if err != nil {
		t.Fatal(err)
	}
	(&Module{svc: f.svc}).UseVocabulary(reg)
	if err := f.svc.checkSubject("toeslag_letter", scope.Private); err != nil {
		t.Fatalf("a private thread on a declared kind: %v", err)
	}
	if err := f.svc.checkSubject("toeslag_letter", scope.Household); !errors.Is(err, vocab.ErrPrivateOnly) {
		t.Fatalf("a household thread on a private-only kind: %v", err)
	}
	// The set's keys are the record kinds.
	if !reg.Known(SetSubjectKind, "toeslag_letter") || !reg.Known(SetSubjectKind, KindDocument) || reg.Known(SetSubjectKind, "note") {
		t.Fatal("record kinds")
	}
}
