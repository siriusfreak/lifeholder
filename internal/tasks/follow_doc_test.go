package tasks

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A to-do another module builds from a document's content (port.FollowDocumentPrefix) follows the
// document: private with it, dismissed when it is deleted; the documents sync leaves it alone. A
// module to-do with another key keeps its own visibility.
func TestFollowDocumentTasks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.svc.documents = &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	doc := uuid.New()
	mk := func(key string) {
		t.Helper()
		if _, _, err := f.svc.CreateTask(ctx, a, port.NewTask{Title: key, SourceKind: SourceDocument, SourceID: doc,
			DedupeKey: key, Visibility: scope.Household}); err != nil {
			t.Fatal(err)
		}
	}
	follow := port.FollowDocumentPrefix + "tax.nk.objection:" + doc.String()
	mk(follow)
	mk("tax.other:" + doc.String())
	if _, err := f.svc.SyncDocuments(ctx, a); err != nil {
		t.Fatal(err)
	}
	if got := docTasks(t, f, b); len(got) != 2 {
		t.Fatalf("spouse before unshare: %+v", got)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, SourceDocument, doc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	got := docTasks(t, f, b)
	if len(got) != 1 || got[0].DedupeKey == follow {
		t.Errorf("spouse after unshare: %+v", got)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.DeleteSubject(ctx, tx, SourceDocument, doc)
	}); err != nil {
		t.Fatal(err)
	}
	for _, x := range docTasks(t, f, a) {
		if x.DedupeKey == follow && (x.Status != StatusDismissed || x.Visibility != scope.Private) {
			t.Errorf("follow to-do after delete: %+v", x)
		}
		if x.DedupeKey != follow && x.Status != StatusOpen {
			t.Errorf("other to-do changed: %+v", x)
		}
	}
}
