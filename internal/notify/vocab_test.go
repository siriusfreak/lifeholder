package notify

import (
	"context"
	"errors"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The module declares the set only: its keys are the channel plugins' (each its unit id).
func TestVocabularyIsTheSetOnly(t *testing.T) {
	var m any = &Module{}
	if _, ok := m.(vocab.Provider); ok {
		t.Fatal("notify declares channel kinds of its own again")
	}
	reg := vocabtest.Registry(t, vocab.Declared{Unit: "notify", Sets: (&Module{}).VocabularySets()})
	if keys := reg.Keys(SetChannelKind); len(keys) != 0 {
		t.Fatalf("kinds = %v", keys)
	}
}

// The column takes any kind of the shape; the write path refuses a kind no unit registers before
// the database, and a registered kind no plugin contributes a driver for at the target check.
func TestChannelKindWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	n := NewChannel{Kind: "pushover", Label: "watch", Target: Target{Topic: "x"}}
	if _, err := f.svc.CreateChannel(ctx, f.hh.A, n); !errors.Is(err, vocab.ErrUnknown) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered kind: %v", err)
	}
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocab.Declared{Unit: "notify", Sets: vocabularySets()},
		vocab.Declared{Unit: "ntfy", Entries: vocab.Values(SetChannelKind, "ntfy")},
		vocab.Declared{Unit: "pushover", Entries: vocab.Values(SetChannelKind, "pushover")}))
	if _, err := f.svc.CreateChannel(ctx, f.hh.A, n); !errors.Is(err, ErrInvalid) || errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("registered kind without a sender: %v", err)
	}
	// The database itself accepts the shape (a channel plugin's rows).
	f.db.MustExec(t, f.hh.A, `INSERT INTO notify_channels (owner_id, household_id, kind, label, target_sealed, target_hint)
		VALUES ($1, $2, 'pushover', 'watch', 'sealed', '')`, f.hh.A.UserID, f.hh.A.HouseholdID)
	if _, err := f.svc.CreateChannel(ctx, f.hh.A, NewChannel{Kind: KindNtfy, Label: "phone", Target: Target{Topic: "abc"}}); err != nil {
		t.Fatal(err)
	}
}
