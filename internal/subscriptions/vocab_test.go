package subscriptions

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	subsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/subscriptions/v1"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The sets hold exactly the values the closed CHECKs listed before F5.
func TestVocabularyIsTodaysCategories(t *testing.T) {
	reg := vocabtest.Registry(t, vocabtest.Owner("subscriptions", &Module{}))
	keys := func(set string) []string {
		var out []string
		for _, e := range reg.Keys(set) {
			out = append(out, e.Key)
		}
		return out
	}
	if got, want := keys(SetCategory), []string{"broadcast", "fitness", "insurance", "loan", "membership", "mobility", "news",
		"other", "rent", "software", "streaming", "telecom", "utilities"}; !slices.Equal(got, want) {
		t.Errorf("categories = %v", got)
	}
	if got := keys(SetTaxKind); !slices.Equal(got, []string{"vorsorge", "werbungskosten"}) {
		t.Errorf("tax kinds = %v", got)
	}
}

// A pack's namespaced category and tax kind are stored once the pack registers them; before that
// the write paths refuse them with the vocabulary's error. The database checks the shape only.
func TestCategoryAndTaxKindWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	cat, kind := Category("nl:zorgverzekering"), TaxKind("nl:zorgkosten")
	if _, err := f.svc.Create(ctx, A, NewSubscription{Name: "Zilveren Kruis", Amount: dec("140.00"), Cadence: Monthly,
		Category: cat}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered category: %v", err)
	}
	sub, err := f.svc.Create(ctx, A, NewSubscription{Name: "Zilveren Kruis", Amount: dec("140.00"), Cadence: Monthly,
		Category: "insurance"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, A, sub.ID, Patch{TaxKind: &kind}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered tax kind: %v", err)
	}
	if _, err := f.svc.Update(ctx, A, sub.ID, Patch{Category: &cat}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered category: %v", err)
	}
	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("subscriptions", &Module{}),
		vocab.Declared{Unit: "nl", Entries: append(vocab.Values(SetCategory, string(cat)), vocab.Values(SetTaxKind, string(kind))...)}))
	got, err := f.svc.Update(ctx, A, sub.ID, Patch{Category: &cat, TaxKind: &kind})
	if err != nil {
		t.Fatal(err)
	}
	if got.Category != cat || got.TaxKind != kind {
		t.Fatalf("stored %q %q", got.Category, got.TaxKind)
	}
	if _, err := f.svc.Create(ctx, A, NewSubscription{Name: "VGZ", Amount: dec("130.00"), Cadence: Monthly, Category: cat}); err != nil {
		t.Fatal(err)
	}
	none := TaxKind("")
	if _, err := f.svc.Update(ctx, A, sub.ID, Patch{TaxKind: &none}); err != nil {
		t.Fatalf("clearing the tax mark: %v", err)
	}
	list, err := f.svc.List(ctx, A, ListFilter{Category: cat})
	if err != nil || len(list) != 2 {
		t.Fatalf("list by the pack category: %d %v", len(list), err)
	}
}

func TestKeysInAnswers(t *testing.T) {
	viewer := uuid.New()
	core := subToProto(Subscription{Category: "insurance", TaxKind: TaxVorsorge, Name: "x"}, viewer)
	pack := subToProto(Subscription{Category: "nl:zorgverzekering", TaxKind: "nl:zorgkosten", Name: "x"}, viewer)
	if core.GetCategory() != subsv1.Category_CATEGORY_INSURANCE || core.GetCategoryKey() != "insurance" ||
		core.GetTaxKind() != subsv1.TaxKind_TAX_KIND_VORSORGE || core.GetTaxKindKey() != "vorsorge" {
		t.Errorf("core: %v", core)
	}
	if pack.GetCategory() != subsv1.Category_CATEGORY_UNSPECIFIED || pack.GetCategoryKey() != "nl:zorgverzekering" ||
		pack.GetTaxKind() != subsv1.TaxKind_TAX_KIND_UNSPECIFIED || pack.GetTaxKindKey() != "nl:zorgkosten" {
		t.Errorf("pack: %v", pack)
	}
	if plain := subToProto(Subscription{Category: "other", Name: "x"}, viewer); plain.TaxKindKey != nil {
		t.Errorf("unmarked: tax_kind_key %q", plain.GetTaxKindKey())
	}
}
