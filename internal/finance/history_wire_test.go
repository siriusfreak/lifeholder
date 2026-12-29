package finance

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// historyRuns returns the change-history runs (§9.55) that recorded an update of the booking.
func (f *fixture) historyRuns(t *testing.T, s scope.Scope, id uuid.UUID) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT COALESCE(array_agg(run_id ORDER BY at, id), '{}') FROM entity_changes
			WHERE table_name = 'transactions' AND row_id = $1 AND op = 'update'`, id).Scan(&out)
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Integration (§9.55 × §9.57): a bulk edit is one change-history run with the bulk run's own id, so
// «История» and the bulk undo name the same run; the undo is a run of its own. A second bulk edit in
// the same request run gets a fresh id.
func TestBulkRunIsHistoryRun(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, a, raw("2026-10-01", "-10.00", "Hotel Lisboa", "Reise 1"), raw("2026-10-02", "-12.00", "Hotel Porto", "Reise 2"))
	list := f.txs(t, A, TxFilter{AccountID: &a.ID, Limit: 10})
	ids := []uuid.UUID{list[0].ID, list[1].ID}

	run := uuid.New()
	ctx := plhistory.With(context.Background(), plhistory.New(plhistory.User, run, "POST /api/finance/transactions/bulk"))
	res, err := f.svc.BulkEdit(ctx, A, BulkInput{IDs: ids, Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}})
	if err != nil {
		t.Fatal(err)
	}
	if res.RunID != run || res.Changed != 2 {
		t.Fatalf("bulk run %+v, want id %s", res, run)
	}
	for _, id := range ids {
		if got := f.historyRuns(t, A, id); len(got) != 1 || got[0] != run {
			t.Fatalf("history runs of %s = %v, want [%s]", id, got, run)
		}
	}
	again, err := f.svc.BulkEdit(ctx, A, BulkInput{IDs: ids, Op: BulkOp{Kind: BulkRemoveTaxTag}})
	if err != nil {
		t.Fatal(err)
	}
	if again.RunID == uuid.Nil || again.RunID == run {
		t.Fatalf("second bulk edit in one run reused the id: %+v", again)
	}

	undo := uuid.New()
	uctx := plhistory.With(context.Background(), plhistory.New(plhistory.User, undo, "POST /api/finance/bulk-runs/{id}/undo"))
	if _, err := f.svc.UndoBulk(uctx, A, run); err != nil {
		t.Fatal(err)
	}
	// Without a request run (a job, a test) the bulk run still gets an id of its own.
	plain := mustBulk(t, f, A, BulkInput{IDs: ids[:1], Op: BulkOp{Kind: BulkSetTaxTag, TaxTag: TagWerbungskosten}})
	if plain.RunID == uuid.Nil {
		t.Fatalf("bulk run without a history run: %+v", plain)
	}
}

// Integration (§9.55 × §9.56): unlocking a checkpoint or a booking, and locking it again, records the
// request's change-history run beside the reason.
func TestUnlockRecordsHistoryRun(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	rs := NewReconcileService(f.svc, &fakeTasks{})
	im := f.importCAMT(t, A, "nov1.xml", camtFile("955.00", "2026-11-10",
		camtRow{"2026-11-02", "1000.00", "Arbeitgeber GmbH", "R1"},
		camtRow{"2026-11-05", "-45.00", "REWE Markt", "R2"}), scope.Private)
	salary := f.find(t, A, im.AccountID, "1000.00")
	r := mustReconcile(t, rs, A, ReconcileInput{AccountID: im.AccountID, AsOf: rday("2026-11-10"), Statement: dd("955.00")})
	if r.Status != ReconcileMatched {
		t.Fatalf("reconciliation %+v", r)
	}
	unlockRun, relockRun, ckRun := uuid.New(), uuid.New(), uuid.New()
	with := func(run uuid.UUID) context.Context {
		return plhistory.With(context.Background(), plhistory.New(plhistory.User, run, "test"))
	}
	if _, err := rs.UnlockTransaction(with(unlockRun), A, salary.ID, "Kategorie korrigieren"); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.RelockTransaction(with(relockRun), A, salary.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Unlock(with(ckRun), A, r.ID, "Kontoauszug korrigiert"); err != nil {
		t.Fatal(err)
	}
	var gotUnlock, gotRelock, gotCk uuid.UUID
	err := f.db.InScope(context.Background(), A, func(tx pgx.Tx) error {
		if err := tx.QueryRow(context.Background(), `SELECT run_id, relock_run_id FROM finance_tx_unlocks WHERE tx_id = $1`,
			salary.ID).Scan(&gotUnlock, &gotRelock); err != nil {
			return err
		}
		return tx.QueryRow(context.Background(), `SELECT unlock_run_id FROM finance_reconciliations WHERE id = $1`, r.ID).Scan(&gotCk)
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotUnlock != unlockRun || gotRelock != relockRun || gotCk != ckRun {
		t.Fatalf("runs unlock %s relock %s checkpoint %s; want %s %s %s", gotUnlock, gotRelock, gotCk, unlockRun, relockRun, ckRun)
	}
}
