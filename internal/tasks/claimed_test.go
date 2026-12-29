package tasks

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A document a module claimed (an energy letter, §9.71) gets no generic deadline or action to-do, and an open
// one made before the claim is dismissed; the appeal to-do of a Bescheid is not affected.
func TestClaimedDocument(t *testing.T) {
	today := *day("2026-11-20")
	letter := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, Source: "upload", DocType: "letter",
		Title: "Willkommen in der Grundversorgung", Deadline: day("2026-12-15"), ActionRequired: "Zählerstand mitteilen", CreatedAt: t0}
	if got := planDocument(letter, today, "ru", defaultLaw); len(got) != 1 || got[0].Key != keyDocDeadline+letter.ID.String() {
		t.Fatalf("unclaimed plan %+v", got)
	}
	claimed := letter
	claimed.Claimed = true
	if got := planDocument(claimed, today, "ru", defaultLaw); len(got) != 0 {
		t.Errorf("claimed plan %+v", got)
	}
	action := DeadlineDocument{ID: uuid.New(), Visibility: scope.Private, Title: "Preisanpassung", ActionRequired: "Prüfen",
		Date: day("2026-11-18"), CreatedAt: t0, Claimed: true}
	if got := planDocument(action, today, "en", defaultLaw); len(got) != 0 {
		t.Errorf("claimed action plan %+v", got)
	}

	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	docs.set(a.UserID, letter)
	if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
		t.Fatal(err)
	}
	if ts := docTasks(t, f, a); len(ts) != 1 || ts[0].Status != StatusOpen {
		t.Fatalf("before the claim %+v", ts)
	}
	docs.set(a.UserID, claimed)
	res, err := f.svc.SyncDocuments(ctx, a)
	if err != nil || res.Dismissed != 1 {
		t.Fatalf("after the claim %+v %v", res, err)
	}
	if ts := docTasks(t, f, a); len(ts) != 1 || ts[0].Status != StatusDismissed {
		t.Errorf("claimed to-do %+v", ts)
	}

	// A to-do the owner edited stays when its document is claimed later.
	other := DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, Source: "upload", DocType: "letter",
		Title: "Jahresabrechnung", Deadline: day("2026-12-20"), ActionRequired: "Nachzahlung überweisen", CreatedAt: t0}
	docs.set(a.UserID, claimed, other)
	if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
		t.Fatal(err)
	}
	var edit Task
	for _, x := range docTasks(t, f, a) {
		if x.SourceID == other.ID {
			edit = x
		}
	}
	title := "Nachzahlung bis 20.12. überweisen"
	if _, err := f.svc.Update(ctx, a, edit.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	otherClaimed := other
	otherClaimed.Claimed = true
	docs.set(a.UserID, claimed, otherClaimed)
	if res, err := f.svc.SyncDocuments(ctx, a); err != nil || res.Dismissed != 0 {
		t.Fatalf("an edited to-do was dismissed %+v %v", res, err)
	}
	for _, x := range docTasks(t, f, a) {
		if x.SourceID == other.ID && x.Status != StatusOpen {
			t.Errorf("edited to-do %+v", x)
		}
	}
}
