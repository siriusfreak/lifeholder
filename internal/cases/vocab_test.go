package cases

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The case kinds are the ten the closed CHECK listed before F5; items take a note or any record
// kind of the composition (every core kind when nothing else is declared).
func TestVocabularyIsTodaysKinds(t *testing.T) {
	reg := vocabtest.Registry(t, vocabtest.Owner("cases", &Module{}))
	var kinds []string
	for _, e := range reg.Keys(SetKind) {
		kinds = append(kinds, e.Key)
	}
	if want := []string{"accident", "dispute", "general", "health", "insurance_claim", "move", "naturalisation", "pension",
		"residence", "tax"}; !slices.Equal(kinds, want) {
		t.Errorf("kinds = %v", kinds)
	}
	for _, k := range []string{ItemDocument, ItemTransaction, ItemTask, ItemExtraction, ItemEmail, ItemNote, ItemDunning} {
		if !reg.Known(SetItemKind, k) {
			t.Errorf("item kind %s refused", k)
		}
	}
	if reg.Known(SetItemKind, "toeslag_letter") {
		t.Error("a kind nobody declares is accepted")
	}
	// The writer keeps the closed list for the core kinds: the seven of before, nothing else.
	svc := &Service{vocab: newVocab()}
	var items []string
	for _, k := range append(refs.CoreKinds(), ItemNote) {
		if svc.knownItemKind(k) {
			items = append(items, k)
		}
	}
	slices.Sort(items)
	if want := []string{"document", "dunning_letter", "email", "mail_extraction", "note", "task", "transaction"}; !slices.Equal(items, want) {
		t.Errorf("item kinds = %v, want %v", items, want)
	}
}

// A pack's case kind and a unit's record kinds work once registered; a household item of a
// private-only kind stays its owner's, like an email.
func TestKindAndItemWrites(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a := f.hh.A
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	f.refs.extra = []string{"toeslag_letter", "toeslag_decision"}
	letter := f.refs.put("toeslag_letter", a.UserID, scope.Private, "Brief")
	decision := f.refs.put("toeslag_decision", a.UserID, scope.Household, "Beschikking")
	kind, hh := Kind("nl:toeslagen"), scope.Household
	if _, err := f.svc.Create(ctx, a, Input{Title: strp("Huurtoeslag"), Kind: &kind}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered case kind: %v", err)
	}
	general := KindGeneral
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Huurtoeslag"), Kind: &general, Visibility: &hh})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: "toeslag_decision", SubjectID: &decision}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("undeclared record kind: %v", err)
	}
	// A core kind outside the closed list of before stays refused: the agent's timeline would not
	// know where its text comes from (a shipment's label may be a mail's).
	f.refs.extra = append(f.refs.extra, "shipment")
	parcel := f.refs.put("shipment", a.UserID, scope.Household, "Paket")
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: "shipment", SubjectID: &parcel}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("core kind outside the item kinds: %v", err)
	}

	kinds, err := refs.NewKindSet(refs.Declared{Unit: "nltoeslagen", Kinds: []refs.KindSpec{
		{Name: "toeslag_letter", PrivateOnly: true}, {Name: "toeslag_decision"}}})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := vocab.New(kinds, vocabtest.Owner("cases", &Module{}),
		vocab.Declared{Unit: "nl", Entries: vocab.Values(SetKind, string(kind))})
	if err != nil {
		t.Fatal(err)
	}
	(&Module{svc: f.svc}).UseVocabulary(reg)
	if _, err := f.svc.Update(ctx, a, c.ID, Input{Kind: &kind}); err != nil {
		t.Fatalf("the pack's kind: %v", err)
	}
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: "toeslag_decision", SubjectID: &decision}); err != nil {
		t.Fatal(err)
	}
	f.refs.set("toeslag_letter", letter, scope.Household) // even if its unit shared the record
	d, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: "toeslag_letter", SubjectID: &letter})
	if err != nil {
		t.Fatal(err)
	}
	if d.Kind != kind {
		t.Errorf("kind = %q", d.Kind)
	}
	vis := map[string]scope.Visibility{}
	for _, it := range d.Items {
		vis[it.Kind] = it.Visibility
	}
	if vis["toeslag_decision"] != scope.Household || vis["toeslag_letter"] != scope.Private {
		t.Fatalf("item visibility = %v", vis)
	}
	if err := f.svc.checkItemVisibility("toeslag_letter", scope.Household); !errors.Is(err, vocab.ErrPrivateOnly) {
		t.Fatalf("household letter: %v", err)
	}
	if err := f.svc.checkItemVisibility(ItemEmail, scope.Household); !errors.Is(err, vocab.ErrPrivateOnly) {
		t.Fatalf("household email: %v", err)
	}
}
