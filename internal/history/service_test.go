package history

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fixture struct {
	d   *dbtest.DB
	h   dbtest.Household
	svc *Service
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	d := dbtest.New(t)
	return fixture{d: d, h: d.SeedHousehold(t), svc: NewService(d, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))}
}

func ctxAs(kind plhistory.Kind, run uuid.UUID, label string) context.Context {
	return plhistory.With(context.Background(), plhistory.New(kind, run, label))
}

func (f fixture) account(t *testing.T, sc scope.Scope, vis scope.Visibility) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.d.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO accounts (owner_id, household_id, visibility, source, name, currency)
			VALUES ($1, $2, $3, 'file', 'Giro', 'EUR') RETURNING id`, sc.UserID, sc.HouseholdID, string(vis)).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// bookings inserts n bookings in one statement, in ctx's run.
func (f fixture) bookings(t *testing.T, ctx context.Context, sc scope.Scope, acct uuid.UUID, vis scope.Visibility, n int) []uuid.UUID {
	t.Helper()
	var ids []uuid.UUID
	err := f.d.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `INSERT INTO transactions (owner_id, household_id, visibility, account_id, booking_date,
			amount, currency, counterparty, source, dedupe_hash, category_key, category_source)
			SELECT $1, $2, $3, $4, DATE '2026-11-01' + i, -10.50 - i, 'EUR', 'REWE', 'csv',
			       encode(sha256(($5 || i)::bytea), 'hex'), 'food.groceries', 'rule'
			  FROM generate_series(1, $6) i RETURNING id`,
			sc.UserID, sc.HouseholdID, string(vis), acct, uuid.NewString(), n)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func (f fixture) setCategory(t *testing.T, ctx context.Context, sc scope.Scope, ids []uuid.UUID, cat string) {
	t.Helper()
	err := f.d.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = 'user' WHERE id = ANY($1)`, ids, cat)
		if err == nil && int(tag.RowsAffected()) != len(ids) {
			err = fmt.Errorf("updated %d of %d", tag.RowsAffected(), len(ids))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f fixture) category(t *testing.T, sc scope.Scope, id uuid.UUID) string {
	t.Helper()
	var c string
	err := f.d.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT COALESCE(category_key, '') FROM transactions WHERE id = $1`, id).Scan(&c)
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (f fixture) proposal(t *testing.T, sc scope.Scope, origin string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.d.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin)
			VALUES ($1, $2, 'finance.set_category', $3) RETURNING id`, sc.UserID, sc.HouseholdID, origin).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAttributionUIPipelineAgent(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	acct := f.account(t, a, scope.Private)
	tx := f.bookings(t, context.Background(), a, acct, scope.Private, 1)[0]

	userRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, userRun, "PATCH /api/finance/transactions/{id}"), a, []uuid.UUID{tx}, "food.restaurants")
	f.setCategory(t, plhistory.With(context.Background(), plhistory.ForJob("pipelines.run_rule", 42, []byte(`{}`))), a,
		[]uuid.UUID{tx}, "shopping.general")
	prop := f.proposal(t, a, "chat")
	args := fmt.Appendf(nil, `{"user_id":%q,"household_id":%q,"proposal_id":%q}`, a.UserID, a.HouseholdID, prop)
	f.setCategory(t, plhistory.With(context.Background(), plhistory.ForJob("actions.execute", 43, args)), a,
		[]uuid.UUID{tx}, "transport.public")
	rule := f.proposal(t, a, "rule")
	args = fmt.Appendf(nil, `{"proposal_id":%q}`, rule)
	f.setCategory(t, plhistory.With(context.Background(), plhistory.ForJob("actions.execute", 44, args)), a,
		[]uuid.UUID{tx}, "food.groceries")
	f.setCategory(t, plhistory.With(context.Background(), plhistory.ForJob("finance.categorize", 45, []byte(`{}`))), a,
		[]uuid.UUID{tx}, "food.restaurants")

	cs, err := f.svc.RecordHistory(context.Background(), a, "transactions", tx, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, c := range cs {
		kinds = append(kinds, c.ActorKind+":"+string(c.Op))
	}
	want := []string{"categorizer:update", "pipeline:update", "agent:update", "pipeline:update", "user:update", "system:insert"}
	if !slices.Equal(kinds, want) {
		t.Fatalf("history = %v, want %v", kinds, want)
	}
	ui := cs[4]
	if ui.RunID == nil || *ui.RunID != userRun || ui.RunLabel != "PATCH /api/finance/transactions/{id}" ||
		ui.ActorID == nil || *ui.ActorID != a.UserID {
		t.Fatalf("user change = %+v", ui)
	}
	cols := map[string]Field{}
	for _, fl := range ui.Fields {
		cols[fl.Column] = fl
	}
	if string(cols["category_key"].Old) != `"food.groceries"` || string(cols["category_key"].New) != `"food.restaurants"` {
		t.Fatalf("fields = %+v", ui.Fields)
	}
	if _, ok := cols["updated_at"]; ok {
		t.Fatal("updated_at is recorded")
	}
	if cs[2].RunID == nil || *cs[2].RunID != prop {
		t.Fatalf("agent run = %v, want the proposal %v", cs[2].RunID, prop)
	}
}

func TestRevertPipelineRunSkipsChangedSince(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	ids := f.bookings(t, ctx, a, acct, scope.Private, 50)

	// A pipeline run recategorises all 50 bookings, one statement per booking like the rules engine.
	run := plhistory.JobRun(777)
	jobCtx := plhistory.With(ctx, plhistory.ForJob("pipelines.run_rule", 777, []byte(`{}`)))
	for _, id := range ids {
		f.setCategory(t, jobCtx, a, []uuid.UUID{id}, "shopping.general")
	}
	// The person corrects two of them by hand afterwards.
	f.setCategory(t, ctxAs(plhistory.User, uuid.New(), "PATCH"), a, ids[:2], "health.pharmacy")

	d, err := f.svc.Run(ctx, a, run)
	if err != nil {
		t.Fatal(err)
	}
	if d.Run.Rows != 50 || d.Run.Updates != 50 || d.Run.ActorKind != "pipeline" || d.Run.Label != "pipelines.run_rule" {
		t.Fatalf("run = %+v", d.Run)
	}
	if d.Preview.Reverted != 48 || len(d.Preview.Conflicts) != 2 {
		t.Fatalf("preview = %+v", d.Preview)
	}
	// The preview changed nothing.
	if got := f.category(t, a, ids[10]); got != "shopping.general" {
		t.Fatalf("preview reverted: %s", got)
	}

	revertRun := uuid.New()
	res, err := f.svc.Revert(ctxAs(plhistory.User, revertRun, "POST /api/history/runs/{run_id}/revert"), a, run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reverted != 48 || len(res.Conflicts) != 2 || res.Skipped != 0 {
		t.Fatalf("revert = %+v", res)
	}
	for _, c := range res.Conflicts {
		if c.Reason != ChangedSince || !slices.Equal(c.Columns, []string{"category_key"}) ||
			(c.RowID != ids[0] && c.RowID != ids[1]) {
			t.Fatalf("conflict = %+v", c)
		}
	}
	if got := f.category(t, a, ids[10]); got != "food.groceries" {
		t.Fatalf("not reverted: %s", got)
	}
	if got := f.category(t, a, ids[0]); got != "health.pharmacy" {
		t.Fatalf("hand change overwritten: %s", got)
	}
	// The revert is a run of its own, by the person, and can itself be reverted.
	rd, err := f.svc.Run(ctx, a, revertRun)
	if err != nil {
		t.Fatal(err)
	}
	if rd.Run.ActorKind != "user" || rd.Run.Rows != 48 || rd.Preview.Reverted != 48 {
		t.Fatalf("revert run = %+v %+v", rd.Run, rd.Preview)
	}
	// Reverting the pipeline run again finds every record moved on.
	again, err := f.svc.Revert(ctx, a, run)
	if err != nil {
		t.Fatal(err)
	}
	if again.Reverted != 0 || len(again.Conflicts) != 50 {
		t.Fatalf("second revert = %+v", again)
	}
}

func TestRevertSkipsCreatedAndGone(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	importRun := uuid.New()
	ids := f.bookings(t, ctxAs(plhistory.Import, importRun, "finance.sync_account"), a, acct, scope.Private, 3)

	res, err := f.svc.Revert(ctx, a, importRun)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reverted != 0 || res.Skipped != 3 {
		t.Fatalf("revert of an import = %+v", res)
	}
	run := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, run, "PATCH"), a, ids, "shopping.general")
	if err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, ids[0])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res, err = f.svc.Revert(ctx, a, run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reverted != 2 || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != Gone {
		t.Fatalf("revert = %+v", res)
	}
	cs, err := f.svc.RecordHistory(ctx, a, "transactions", ids[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 3 || cs[0].Op != OpDelete || len(cs[0].Fields) != 0 {
		t.Fatalf("deleted record history = %+v", cs)
	}
	if _, err := f.svc.Revert(ctx, a, uuid.New()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown run: %v", err)
	}
	if _, err := f.svc.RecordHistory(ctx, a, "users", ids[0], 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown table: %v", err)
	}
}

func TestPrivacyHistoryKeepsPrivateVisibility(t *testing.T) {
	f := newFixture(t)
	a, b := f.h.A, f.h.B
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	tx := f.bookings(t, ctx, a, acct, scope.Private, 1)[0]
	privRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, privRun, "PATCH"), a, []uuid.UUID{tx}, "health.pharmacy")
	f.setCategory(t, ctxAs(plhistory.User, uuid.New(), "PATCH"), a, []uuid.UUID{tx}, "travel.hotel")

	// The owner shares the booking later; the changes made while it was private stay private, and so
	// does the change that shared it (its old values are private). What the spouse sees starts with the
	// value the booking had when it was shared.
	if err := f.d.InScope(ctxAs(plhistory.User, uuid.New(), "PATCH"), a, func(t pgx.Tx) error {
		_, err := t.Exec(ctx, `UPDATE transactions SET visibility = 'household' WHERE id = $1`, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sharedRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, sharedRun, "PATCH"), a, []uuid.UUID{tx}, "food.groceries")
	// The spouse may categorise the shared booking (co-owned); that change is the owner's history row,
	// household-visible, and the actor is the spouse.
	spouseRun := uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, spouseRun, "PATCH"), b, []uuid.UUID{tx}, "food.restaurants")

	mine, err := f.svc.RecordHistory(ctx, a, "transactions", tx, 0)
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := f.svc.RecordHistory(ctx, b, "transactions", tx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 6 || len(theirs) != 2 {
		t.Fatalf("owner sees %d, spouse sees %d", len(mine), len(theirs))
	}
	for _, c := range theirs {
		for _, fl := range c.Fields {
			if string(fl.Old) == `"health.pharmacy"` || string(fl.New) == `"health.pharmacy"` {
				t.Fatal("the private value reached the spouse")
			}
		}
	}
	if theirs[0].ActorID == nil || *theirs[0].ActorID != b.UserID {
		t.Fatalf("spouse change actor = %v", theirs[0].ActorID)
	}
	if _, err := f.svc.Run(ctx, b, privRun); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse reads the private run: %v", err)
	}
	if _, err := f.svc.Revert(ctx, b, privRun); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse reverts the private run: %v", err)
	}
	runs, err := f.svc.Runs(ctx, b, RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.RunID == privRun {
			t.Fatal("private run listed for the spouse")
		}
	}
	// The spouse reverts their own change on the shared booking.
	res, err := f.svc.Revert(ctx, b, spouseRun)
	if err != nil || res.Reverted != 1 {
		t.Fatalf("spouse revert = %+v, %v", res, err)
	}
	if got := f.category(t, a, tx); got != "food.groceries" {
		t.Fatalf("after spouse revert: %s", got)
	}

	// Nobody can write a history row in the spouse's name or for the spouse's private record.
	err = f.d.InScope(ctx, b, func(tx2 pgx.Tx) error {
		_, err := tx2.Exec(ctx, `INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op, actor_kind, actor_id)
			VALUES ($1, $2, 'private', 'transactions', $3, 'update', 'user', $4)`, a.UserID, a.HouseholdID, tx, b.UserID)
		return err
	})
	if err == nil {
		t.Fatal("spouse wrote a private history row of the owner")
	}
	err = f.d.InScope(ctx, b, func(tx2 pgx.Tx) error {
		_, err := tx2.Exec(ctx, `INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op, actor_kind, actor_id)
			VALUES ($1, $2, 'private', 'transactions', $3, 'update', 'user', $4)`, b.UserID, b.HouseholdID, tx, a.UserID)
		return err
	})
	if err == nil {
		t.Fatal("history row written in the spouse's name")
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			row := uuid.New()
			_, err := tx.Exec(ctx, `INSERT INTO entity_changes (owner_id, household_id, visibility, table_name, row_id, op, actor_kind, actor_id)
				VALUES ($1, $2, $3, 'transactions', $4, 'update', 'user', $1)`, s.UserID, s.HouseholdID, string(v), row)
			return row, err
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entity_changes WHERE row_id = $1)`, id).Scan(&ok)
			return ok, err
		})
}

func TestUnscopedAndMalformedSettingsNeverFailWrites(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	ids := f.bookings(t, ctx, a, acct, scope.Private, 1)
	err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('lh.actor', 'root', true), set_config('lh.run_id', 'nope', true)`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE transactions SET category_key = 'shopping.general' WHERE id = $1`, ids[0])
		return err
	})
	if err != nil {
		t.Fatalf("malformed settings failed the write: %v", err)
	}
	cs, err := f.svc.RecordHistory(ctx, a, "transactions", ids[0], 1)
	if err != nil {
		t.Fatal(err)
	}
	if cs[0].ActorKind != "system" || cs[0].RunID != nil {
		t.Fatalf("change = %+v", cs[0])
	}
}

func TestPrune(t *testing.T) {
	f := newFixture(t)
	a, b := f.h.A, f.h.B
	ctx := context.Background()
	acct := f.account(t, a, scope.Household)
	ids := f.bookings(t, ctx, a, acct, scope.Household, 3)
	f.setCategory(t, ctx, b, ids, "shopping.general") // the spouse's change, the owner's rows
	// Age everything by three years through the owner (superuser-free: the app cannot UPDATE history,
	// so the test moves the clock instead).
	f.svc.clock = fixedClock(time.Now().Add(3 * 365 * 24 * time.Hour))
	n, err := f.svc.Prune(ctx, b)
	if err != nil || n != 0 {
		t.Fatalf("spouse pruned %d (%v): only the owner prunes", n, err)
	}
	n, err = f.svc.Prune(ctx, a)
	if err != nil || n != 6 {
		t.Fatalf("owner pruned %d, %v", n, err)
	}
}

type fixedClock time.Time

func (c fixedClock) Now() time.Time { return time.Time(c) }

func TestCollectFoldsARun(t *testing.T) {
	row := uuid.New()
	ts := collect([]Change{
		{Table: "transactions", RowID: row, Op: OpUpdate, Fields: []Field{{Column: "a", Old: []byte(`1`), New: []byte(`2`)}}},
		{Table: "transactions", RowID: row, Op: OpUpdate, Fields: []Field{{Column: "a", Old: []byte(`2`), New: []byte(`3`)},
			{Column: "b", Old: []byte(`"x"`), New: []byte(`"y"`)}}},
	})
	if len(ts) != 1 || string(ts[0].old["a"]) != "1" || string(ts[0].new["a"]) != "3" || string(ts[0].old["b"]) != `"x"` {
		t.Fatalf("collect = %+v", ts[0])
	}
}

// A foreign-key action of one member's statement that changes the spouse's private record must not
// fail the statement: deleting a household rule sets category_rule_id null on the spouse's private
// bookings it categorised. Regression: the history row (private, the spouse's, written by the
// member) was refused by the insert policy and the delete failed with 42501.
func TestForeignKeyActionOnSpousePrivateRecordNeverFailsTheWrite(t *testing.T) {
	f := newFixture(t)
	a, b := f.h.A, f.h.B
	ctx := context.Background()
	var rule uuid.UUID
	if err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO finance_rules (owner_id, household_id, visibility, field, op, value, category_key)
			VALUES ($1, $2, 'household', 'counterparty', 'contains', 'REWE', 'food.groceries') RETURNING id`,
			a.UserID, a.HouseholdID).Scan(&rule)
	}); err != nil {
		t.Fatal(err)
	}
	acct := f.account(t, b, scope.Private)
	ids := f.bookings(t, ctx, b, acct, scope.Private, 2)
	// The household rule categorised the spouse's private bookings (the categoriser runs as B).
	if err := f.d.InScope(ctxAs(plhistory.Categorizer, uuid.New(), "finance.categorize"), b, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE transactions SET category_rule_id = $2 WHERE id = ANY($1)`, ids, rule)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	delRun := uuid.New()
	if err := f.d.InScope(ctxAs(plhistory.User, delRun, "DELETE /api/finance/rules/{id}"), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM finance_rules WHERE id = $1`, rule)
		return err
	}); err != nil {
		t.Fatalf("deleting the household rule failed: %v", err)
	}
	var left int
	if err := f.d.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM transactions WHERE id = ANY($1) AND category_rule_id IS NOT NULL`, ids).Scan(&left)
	}); err != nil || left != 0 {
		t.Fatalf("rule still referenced by %d bookings (%v)", left, err)
	}
	// Nothing of the spouse's private bookings is recorded in the member's run.
	if _, err := f.svc.Run(ctx, a, delRun); !errors.Is(err, ErrNotFound) {
		t.Fatalf("member's run lists the spouse's private bookings: %v", err)
	}

	// The same for a cascade delete of the spouse's private rows (delete markers): A deletes the
	// shared tax year, which cascades to B's private tax item in it.
	var year, item uuid.UUID
	if err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		// A year is written with its unit since the contract release (T10); a unit without members is enough here.
		return tx.QueryRow(ctx, `WITH u AS (INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
				VALUES ($1, $2, 'household', 'DE', 'de:single') RETURNING id)
			INSERT INTO tax_years (owner_id, household_id, visibility, year, jurisdiction, tax_unit_id)
			SELECT $1, $2, 'household', 2025, 'DE', u.id FROM u RETURNING id`, a.UserID, a.HouseholdID).Scan(&year)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.d.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description, amount, origin)
			VALUES ($1, $2, 'private', $3, 'wk.arbeitsmittel', 'Laptop', 999, 'manual') RETURNING id`,
			b.UserID, b.HouseholdID, year).Scan(&item)
	}); err != nil {
		t.Fatal(err)
	}
	yearRun := uuid.New()
	if err := f.d.InScope(ctxAs(plhistory.User, yearRun, "DELETE"), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM tax_years WHERE id = $1`, year)
		return err
	}); err != nil {
		t.Fatalf("deleting the shared tax year failed: %v", err)
	}
	if _, err := f.svc.RecordHistory(ctx, a, "tax_items", item, 0); err != nil {
		t.Fatal(err)
	}
	if cs, _ := f.svc.RecordHistory(ctx, a, "tax_items", item, 0); len(cs) != 0 {
		t.Fatalf("the member sees the spouse's private item: %+v", cs)
	}
}

// The owner deleting a shared record leaves a private marker: un-sharing and deleting look the same
// to the spouse (both make the record vanish without a visible trace).
func TestOwnerDeleteMarkerIsPrivate(t *testing.T) {
	f := newFixture(t)
	a, b := f.h.A, f.h.B
	ctx := context.Background()
	acct := f.account(t, a, scope.Household)
	ids := f.bookings(t, ctx, a, acct, scope.Household, 2)
	if err := f.d.InScope(ctxAs(plhistory.User, uuid.New(), "DELETE"), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, ids[0])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	mine, err := f.svc.RecordHistory(ctx, a, "transactions", ids[0], 0)
	if err != nil || len(mine) != 2 || mine[0].Op != OpDelete {
		t.Fatalf("owner history = %+v, %v", mine, err)
	}
	theirs, err := f.svc.RecordHistory(ctx, b, "transactions", ids[0], 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range theirs {
		if c.Op == OpDelete {
			t.Fatal("the spouse sees the owner's delete marker")
		}
	}
	// The spouse deleting the shared record is recorded for both (the spouse knows they did it).
	if err := f.d.InScope(ctxAs(plhistory.User, uuid.New(), "DELETE"), b, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, ids[1])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	mine, err = f.svc.RecordHistory(ctx, a, "transactions", ids[1], 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) > 0 && mine[0].Op == OpDelete && (mine[0].ActorID == nil || *mine[0].ActorID != b.UserID) {
		t.Fatalf("spouse delete = %+v", mine[0])
	}
}

// Reverting a run that saved a split must not restore the booking alone: the split head and parts
// the run created would remain behind a booking that is no longer marked split.
func TestRevertRefusesSplitRunRecords(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	tx := f.bookings(t, ctx, a, acct, scope.Private, 1)[0] // amount -11.50
	run := uuid.New()
	err := f.d.InScope(ctxAs(plhistory.User, run, "PUT /api/finance/transactions/{id}/split"), a, func(t pgx.Tx) error {
		var split uuid.UUID
		if err := t.QueryRow(ctx, `INSERT INTO finance_tx_splits (owner_id, household_id, tx_id, created_by, prev_category, prev_source)
			VALUES ($1, $2, $3, $1, 'food.groceries', 'rule') RETURNING id`, a.UserID, a.HouseholdID, tx).Scan(&split); err != nil {
			return err
		}
		if _, err := t.Exec(ctx, `INSERT INTO finance_tx_split_parts (owner_id, household_id, split_id, tx_id, position, category_key, amount)
			VALUES ($1, $2, $3, $4, 0, 'food.groceries', -6.50), ($1, $2, $3, $4, 1, 'health.pharmacy', -5.00)`,
			a.UserID, a.HouseholdID, split, tx); err != nil {
			return err
		}
		_, err := t.Exec(ctx, `UPDATE transactions SET category_key = NULL, category_source = 'split' WHERE id = $1`, tx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Revert(ctx, a, run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reverted != 0 || res.Skipped != 3 || len(res.Conflicts) != 1 ||
		res.Conflicts[0].Reason != NotRevertable || res.Conflicts[0].RowID != tx {
		t.Fatalf("revert of a split run = %+v", res)
	}
	var src string
	if err := f.d.InScope(ctx, a, func(t pgx.Tx) error {
		return t.QueryRow(ctx, `SELECT category_source FROM transactions WHERE id = $1`, tx).Scan(&src)
	}); err != nil || src != "split" {
		t.Fatalf("booking source = %q (%v), want still split", src, err)
	}
}

func TestRevertTooLargeCountsUpdatesOnly(t *testing.T) {
	var cs []Change
	// Many insert markers do not make a run too large (they are only skipped)…
	for range MaxRevertRows + 10 {
		cs = append(cs, Change{Table: "documents", RowID: uuid.New(), Op: OpInsert})
	}
	if n := updatedCount(collect(cs)); n != 0 {
		t.Fatalf("updated = %d", n)
	}
	// …more updated records than one revert handles do.
	for range MaxRevertRows + 1 {
		cs = append(cs, Change{Table: "documents", RowID: uuid.New(), Op: OpUpdate,
			Fields: []Field{{Column: "title", Old: []byte(`"a"`), New: []byte(`"b"`)}}})
	}
	if _, err := revertRun(context.Background(), nil, cs); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

// Integration (§9.55 × §9.56): "revert this run" honours a reconciliation checkpoint's lock like the
// module's own edits: a locked booking is listed as not allowed and keeps its category; once the
// booking is unlocked with a reason, the revert restores it.
func TestRevertHonoursReconciliationLock(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	acct := f.account(t, a, scope.Private)
	ids := f.bookings(t, ctx, a, acct, scope.Private, 3) // 2026-11-02, -03, -04
	run := plhistory.JobRun(4242)
	jobCtx := plhistory.With(ctx, plhistory.ForJob("pipelines.run_rule", 4242, []byte(`{}`)))
	f.setCategory(t, jobCtx, a, ids, "shopping.general")

	var ck uuid.UUID
	err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO finance_reconciliations (owner_id, household_id, visibility, account_id, as_of,
			currency, statement_balance, computed_balance, basis, bookings, bookings_total, status, source)
			VALUES ($1, $2, 'private', $3, DATE '2026-11-03', 'EUR', -23.00, -23.00, 'zero', 2, -23.00, 'matched', 'manual')
			RETURNING id`, a.UserID, a.HouseholdID, acct).Scan(&ck)
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Revert(ctxAs(plhistory.User, uuid.New(), "revert"), a, run)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reverted != 1 || len(res.Conflicts) != 2 {
		t.Fatalf("revert over a checkpoint = %+v", res)
	}
	for _, c := range res.Conflicts {
		if c.Reason != NotAllowed || (c.RowID != ids[0] && c.RowID != ids[1]) {
			t.Fatalf("conflict = %+v", c)
		}
	}
	if got := f.category(t, a, ids[0]); got != "shopping.general" {
		t.Fatalf("locked booking reverted: %s", got)
	}
	if got := f.category(t, a, ids[2]); got != "food.groceries" {
		t.Fatalf("unlocked booking not reverted: %s", got)
	}
	err = f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO finance_tx_unlocks (owner_id, household_id, visibility, tx_id, reconciliation_id, reason)
			VALUES ($1, $2, 'private', $3, $4, 'Kategorie')`, a.UserID, a.HouseholdID, ids[0], ck)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.svc.Revert(ctxAs(plhistory.User, uuid.New(), "revert"), a, run)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.category(t, a, ids[0]); got != "food.groceries" || again.Reverted != 1 {
		t.Fatalf("after unlock: %s %+v", got, again)
	}
}

// Un-sharing or deleting a shared record hides its earlier household history from the spouse: the
// old values of a record the spouse no longer sees stay the owner's.
func TestUnshareAndDeleteHideEarlierHistory(t *testing.T) {
	f := newFixture(t)
	a, b := f.h.A, f.h.B
	ctx := context.Background()
	acct := f.account(t, a, scope.Household)
	ids := f.bookings(t, ctx, a, acct, scope.Household, 2)
	ownerRun, spouseRun := uuid.New(), uuid.New()
	f.setCategory(t, ctxAs(plhistory.User, ownerRun, "PATCH"), a, ids, "health.pharmacy")
	f.setCategory(t, ctxAs(plhistory.User, spouseRun, "PATCH"), b, ids, "food.restaurants")
	seen := func(sc scope.Scope, id uuid.UUID) int {
		t.Helper()
		cs, err := f.svc.RecordHistory(ctx, sc, "transactions", id, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(cs)
	}
	if seen(b, ids[0]) != 3 || seen(b, ids[1]) != 3 {
		t.Fatalf("spouse sees %d and %d before", seen(b, ids[0]), seen(b, ids[1]))
	}
	if err := f.d.InScope(ctxAs(plhistory.User, uuid.New(), "PATCH"), a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE transactions SET visibility = 'private' WHERE id = $1`, ids[0]); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM transactions WHERE id = $1`, ids[1])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n0, n1 := seen(b, ids[0]), seen(b, ids[1]); n0 != 0 || n1 != 0 {
		t.Fatalf("spouse still sees %d (un-shared) and %d (deleted) history rows", n0, n1)
	}
	if n0, n1 := seen(a, ids[0]), seen(a, ids[1]); n0 != 4 || n1 != 4 {
		t.Fatalf("owner sees %d and %d", n0, n1)
	}
	if _, err := f.svc.Run(ctx, b, ownerRun); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse reads the owner's run of now-hidden records: %v", err)
	}
	// The spouse can neither hide the owner's rows nor make any row household again.
	err := f.d.InScope(ctx, b, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE entity_changes SET visibility = 'private' WHERE owner_id = $1`, a.UserID)
		if err == nil && tag.RowsAffected() != 0 {
			return fmt.Errorf("spouse hid %d rows of the owner", tag.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE entity_changes SET visibility = 'household' WHERE row_id = $1`, ids[0])
		return err
	})
	if err == nil {
		t.Fatal("history made household again")
	}
	err = f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE entity_changes SET changes = '{}' WHERE row_id = $1`, ids[0])
		return err
	})
	if err == nil {
		t.Fatal("history values rewritten")
	}
}

// A run that replaced a document's file is not revertable record by record (the replaced blob is
// gone); a run's status change is left alone while its other columns are restored.
func TestRevertLeavesDocumentFileAndStatus(t *testing.T) {
	f := newFixture(t)
	a := f.h.A
	ctx := context.Background()
	var doc uuid.UUID
	oldBlob := uuid.New()
	if err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, blob_key, sha256, mime_type, size_bytes, title,
			source, status) VALUES ($1, $2, $3, sha256('a'), 'application/pdf', 10, 'Vertrag', 'upload', 'extracted')
			RETURNING id`, a.UserID, a.HouseholdID, oldBlob).Scan(&doc)
	}); err != nil {
		t.Fatal(err)
	}
	fileRun, editRun := uuid.New(), uuid.New()
	if err := f.d.InScope(ctxAs(plhistory.User, fileRun, "POST"), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET blob_key = $2, sha256 = sha256('b'), size_bytes = 9,
			original_blob_key = blob_key, original_sha256 = sha256, original_size = size_bytes, page_count = 2 WHERE id = $1`,
			doc, uuid.New())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.Revert(ctx, a, fileRun)
	if err != nil || res.Reverted != 0 || len(res.Conflicts) != 1 || res.Conflicts[0].Reason != NotRevertable {
		t.Fatalf("file run revert = %+v, %v", res, err)
	}
	if err := f.d.InScope(ctxAs(plhistory.User, editRun, "PATCH"), a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE documents SET title = 'Mietvertrag', status = 'uploaded' WHERE id = $1`, doc)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if res, err = f.svc.Revert(ctx, a, editRun); err != nil || res.Reverted != 1 {
		t.Fatalf("edit run revert = %+v, %v", res, err)
	}
	var title, status string
	var blob uuid.UUID
	if err := f.d.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT title, status, blob_key FROM documents WHERE id = $1`, doc).Scan(&title, &status, &blob)
	}); err != nil {
		t.Fatal(err)
	}
	if title != "Vertrag" || status != "uploaded" || blob == oldBlob {
		t.Fatalf("after revert: title %q status %q blob reverted %v", title, status, blob == oldBlob)
	}
}
