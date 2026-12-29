package tasks

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func keyTasks(t *testing.T, f *fixture, s scope.Scope) map[string]Task {
	t.Helper()
	out := map[string]Task{}
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT `+taskColumns+` FROM tasks WHERE dedupe_key IS NOT NULL`)
		if err != nil {
			return err
		}
		ts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
		for _, x := range ts {
			out[x.DedupeKey] = x
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// Review: the Zuwendungsbestätigung to-do of a donation from a shared account (its title names the
// payee and the amount) turns private when the account does, and is dismissed when it is deleted;
// other to-dos keep theirs.
func TestTransactionDerivedDonationTasks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	booking, other := uuid.New(), uuid.New()
	don := "tax.unterhalt:2025:" + booking.String() + ":zuwendungsbestaetigung"
	keep := "tax.unterhalt:2025:" + other.String() + ":zuwendungsbestaetigung"
	for _, k := range []string{don, keep} {
		if _, _, err := f.svc.CreateTask(ctx, a, port.NewTask{Title: "Zuwendungsbestätigung", DedupeKey: k,
			Visibility: scope.Household}); err != nil {
			t.Fatal(err)
		}
	}
	if got := keyTasks(t, f, b); len(got) != 2 {
		t.Fatalf("spouse before: %+v", got)
	}
	run := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := f.db.InScope(ctx, a, fn); err != nil {
			t.Fatal(err)
		}
	}
	run(func(tx pgx.Tx) error {
		return TransactionDerived{}.SetSubjectsVisibility(ctx, tx, "transaction", []uuid.UUID{booking}, scope.Private)
	})
	got := keyTasks(t, f, b)
	if _, leak := got[don]; leak || len(got) != 1 {
		t.Errorf("spouse after unshare: %+v", got)
	}
	run(func(tx pgx.Tx) error {
		return TransactionDerived{}.DeleteSubjects(ctx, tx, "transaction", []uuid.UUID{booking})
	})
	own := keyTasks(t, f, a)
	if own[don].Status != StatusDismissed || own[keep].Status != StatusOpen || own[keep].Visibility != scope.Household {
		t.Errorf("after delete: %+v", own)
	}
}
