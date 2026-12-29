package tasks

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A duplex merge (documents §9.69) records the to-dos retiring its sources dismisses; its undo
// reopens exactly those still dismissed from that moment, not one a person dismissed later.
func TestReopenDismissedByMerge(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	doc := uuid.New()
	var keep, later uuid.UUID
	var at time.Time
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		for i, dst := range []*uuid.UUID{&keep, &later} {
			if err := tx.QueryRow(ctx, `INSERT INTO tasks (owner_id, household_id, title, origin, source_kind, source_id, dedupe_key)
				VALUES ($1, $2, 'Frist', 'module', 'document', $3, $4) RETURNING id`, a.UserID, a.HouseholdID, doc,
				"doc.deadline:"+doc.String()+":"+string(rune('a'+i))).Scan(dst); err != nil {
				return err
			}
		}
		ids, err := DocumentDerived{}.OpenSubjectTasks(ctx, tx, SourceDocument, doc)
		if err != nil || len(ids) != 2 {
			t.Fatalf("open = %v %v", ids, err)
		}
		if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&at); err != nil {
			return err
		}
		return DocumentDerived{}.DeleteSubject(ctx, tx, SourceDocument, doc)
	})
	if err != nil {
		t.Fatal(err)
	}
	// A person dismisses one again later (another time).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tasks SET completed_at = completed_at + interval '1 minute' WHERE id = $1`, later)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		n, err = DocumentDerived{}.ReopenDismissed(ctx, tx, []uuid.UUID{keep, later}, at)
		return err
	}); err != nil || n != 1 {
		t.Fatalf("reopened %d: %v", n, err)
	}
	// The spouse cannot reopen the owner's to-dos.
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		n, err := DocumentDerived{}.ReopenDismissed(ctx, tx, []uuid.UUID{later}, at.Add(time.Minute))
		if n != 0 {
			t.Errorf("spouse reopened %d", n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
