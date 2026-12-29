package documents

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

func TestEvidenceAppliesThePrivateOnlyRule(t *testing.T) {
	kinds, err := refs.NewKindSet(refs.Declared{Unit: "mail", Kinds: []refs.KindSpec{{Name: "email", PrivateOnly: true}}},
		refs.Declared{Unit: "sample", Kinds: []refs.KindSpec{{Name: "sample_note"}}})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := vocab.New(kinds)
	if err != nil {
		t.Fatal(err)
	}
	e := &Evidence{vocab: func() (*vocab.Registry, bool) { return reg, true }}
	doc, mail, note := refs.Key{Kind: "document", ID: uuid.New()}, refs.Key{Kind: "email", ID: uuid.New()},
		refs.Key{Kind: "sample_note", ID: uuid.New()}
	if err := e.Check(EvidenceLink{From: note, To: mail, Visibility: scope.Household}); !errors.Is(err, vocab.ErrPrivateOnly) {
		t.Fatalf("a household-visible link to an email: %v", err)
	}
	if err := e.Check(EvidenceLink{From: note, To: mail}); err != nil {
		t.Fatalf("a private link to an email: %v", err)
	}
	if err := e.Check(EvidenceLink{From: refs.Key{Kind: "stranger", ID: uuid.New()}, To: doc}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("an unknown kind: %v", err)
	}
	if err := (&Evidence{vocab: func() (*vocab.Registry, bool) { return nil, false }}).Check(EvidenceLink{From: note, To: doc}); !errors.Is(err, ErrNoVocabulary) {
		t.Fatalf("before the vocabulary: %v", err)
	}

	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	conf := 0.8
	link := EvidenceLink{From: note, To: doc, Role: "source", Confidence: &conf, Visibility: scope.Household}
	for range 2 { // the second write updates the first
		if err := d.InScope(ctx, hh.A, func(tx pgx.Tx) error { return e.Link(ctx, tx, hh.A, link) }); err != nil {
			t.Fatal(err)
		}
	}
	count := func(sc scope.Scope) (n int) {
		if err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_kind = 'sample_note'`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(hh.A) != 1 || count(hh.B) != 1 {
		t.Fatalf("the shared link: A sees %d, B sees %d", count(hh.A), count(hh.B))
	}
	if err := d.InScope(ctx, hh.A, func(tx pgx.Tx) error { return e.Unlink(ctx, tx, hh.A, note, doc, "source") }); err != nil {
		t.Fatal(err)
	}
	if count(hh.A) != 0 {
		t.Fatal("unlinked, still there")
	}
}
