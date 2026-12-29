package search

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// A unit's private-only kind escapes the database's mail rule (its name does not start with mail),
// so the chunk writer refuses its household chunks once the composition's kinds arrive.
func TestPrivateOnlyKindsStayPrivate(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	letters := newFakeChunker("toeslag_letter")
	x := NewIndex(f.db, chunkerMap{"toeslag_letter": letters}, nil, f.jobs, discard, EmbedConfig{})
	id := uuid.New()
	letters.set(id, fakeRecord{owner: f.hh.A, vis: scope.Household, parts: []string{"Beschikking huurtoeslag"}})
	if _, err := x.Index(ctx, f.hh.A, "toeslag_letter", id); err != nil {
		t.Fatalf("before the rules arrive the database alone decides: %v", err)
	}
	kinds, err := refs.NewKindSet(refs.Declared{Unit: "nltoeslagen", Kinds: []refs.KindSpec{{Name: "toeslag_letter", PrivateOnly: true}}})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := vocab.New(kinds)
	if err != nil {
		t.Fatal(err)
	}
	(&Module{index: x}).UseVocabulary(reg)
	(&Module{index: x}).UseVocabulary(nil) // ignored
	other := uuid.New()
	letters.set(other, fakeRecord{owner: f.hh.A, vis: scope.Household, parts: []string{"Voorlopige berekening"}})
	if _, err := x.Index(ctx, f.hh.A, "toeslag_letter", other); !errors.Is(err, index.ErrPrivateOnly) {
		t.Fatalf("household chunk of a private-only kind: %v", err)
	}
	letters.set(other, fakeRecord{owner: f.hh.A, vis: scope.Private, parts: []string{"Voorlopige berekening"}})
	if _, err := x.Index(ctx, f.hh.A, "toeslag_letter", other); err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return x.SetSubjectVisibility(ctx, tx, "toeslag_letter", other, scope.Household)
	})
	if !errors.Is(err, index.ErrPrivateOnly) {
		t.Fatalf("re-sharing: %v", err)
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return x.SetSubjectsVisibility(ctx, tx, "toeslag_letter", []uuid.UUID{other}, scope.Household)
	})
	if !errors.Is(err, index.ErrPrivateOnly) {
		t.Fatalf("re-sharing many: %v", err)
	}
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return x.SetSubjectVisibility(ctx, tx, "toeslag_letter", other, scope.Private)
	})
	if err != nil {
		t.Fatal(err)
	}
}
