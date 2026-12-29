package db_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestSchemaRLS(t *testing.T) {
	d := dbtest.New(t)
	dbtest.SchemaRLSCheck(t, d, nil)
}

func insertEvidence(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id)
		VALUES ($1, $2, $3, 'tax_item', $4, 'document', $5) RETURNING id`,
		s.UserID, s.HouseholdID, string(v), uuid.New(), uuid.New()).Scan(&id)
	return id, err
}

func readByID(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
		return n == 1, err
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"evidence_links", insertEvidence},
		{"proposed_actions", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO proposed_actions (owner_id, household_id, visibility, action_kind, origin)
				VALUES ($1, $2, $3, 'doc.tag', 'agent') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}},
		{"events", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			id := uuid.Must(uuid.NewV7())
			_, err := tx.Exec(ctx, `INSERT INTO events (id, kind, subject_kind, subject_id, owner_id, household_id, visibility, correlation_id, origin)
				VALUES ($1, 'document.created', 'document', $2, $3, $4, $5, $1, 'user')`, id, uuid.New(), s.UserID, s.HouseholdID, string(v))
			return id, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, readByID(tc.table))
		})
	}
}

func TestWritePolicies(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()

	var shared uuid.UUID
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		shared, err = insertEvidence(ctx, tx, h.A, scope.Household)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		as       scope.Scope
		sql      string
		args     []any
		wantErr  string // SQLSTATE, "" = no error
		wantRows int64
	}{
		{"insert for someone else", h.B, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id) VALUES ($1, $2, 'a', $3, 'b', $3)`,
			[]any{h.A.UserID, h.ID, uuid.New()}, "42501", 0},
		{"B updates A's shared row: no rows", h.B, `UPDATE evidence_links SET role = 'x' WHERE id = $1`, []any{shared}, "", 0},
		{"B deletes A's shared row: no rows", h.B, `DELETE FROM evidence_links WHERE id = $1`, []any{shared}, "", 0},
		{"A changes owner_id", h.A, `UPDATE evidence_links SET owner_id = $2 WHERE id = $1`, []any{shared, h.B.UserID}, "23514", 0},
		{"A changes household_id", h.A, `UPDATE evidence_links SET household_id = $2 WHERE id = $1`, []any{shared, uuid.New()}, "23514", 0},
		{"A changes visibility", h.A, `UPDATE evidence_links SET visibility = 'private' WHERE id = $1`, []any{shared}, "", 1},
		{"app cannot update events", h.A, `UPDATE events SET depth = 1`, nil, "42501", 0},
		{"app cannot delete proposals", h.A, `DELETE FROM proposed_actions`, nil, "42501", 0},
		{"user cannot change own role", h.A, `UPDATE users SET role = 'member' WHERE id = $1`, []any{h.A.UserID}, "42501", 0},
		{"user changes own locale", h.A, `UPDATE users SET locale = 'en' WHERE id = $1`, []any{h.A.UserID}, "", 1},
		{"user cannot change spouse", h.A, `UPDATE users SET locale = 'en' WHERE id = $1`, []any{h.B.UserID}, "", 0},
		{"app cannot insert users", h.A, `INSERT INTO users (household_id, email) VALUES ($1, 'x@example.test')`, []any{h.ID}, "42501", 0},
		{"user opts into LLM fallback", h.A, `UPDATE users SET llm_fallback_private = true WHERE id = $1`, []any{h.A.UserID}, "", 1},
		{"spouse-owned household event", h.B, `INSERT INTO events (id, kind, subject_kind, subject_id, owner_id, household_id, visibility, correlation_id, origin)
			VALUES ($1, 'document.created', 'document', $2, $3, $4, 'household', $1, 'user')`, []any{uuid.Must(uuid.NewV7()), uuid.New(), h.A.UserID, h.ID}, "42501", 0},
		{"app cannot mark a migration applied", h.A, `INSERT INTO goose_db_version (version_id, is_applied) VALUES (20990101000000, true)`, nil, "42501", 0},
		{"app cannot delete migration rows", h.A, `DELETE FROM goose_db_version`, nil, "42501", 0},
		{"app cannot touch river_migration", h.A, `DELETE FROM river_migration`, nil, "42501", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var rows int64
			err := d.InScope(ctx, tc.as, func(tx pgx.Tx) error {
				tag, err := tx.Exec(ctx, tc.sql, tc.args...)
				rows = tag.RowsAffected()
				return err
			})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if rows != tc.wantRows {
					t.Fatalf("rows = %d, want %d", rows, tc.wantRows)
				}
				return
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.wantErr {
				t.Fatalf("err = %v, want SQLSTATE %s", err, tc.wantErr)
			}
		})
	}
}

func TestVisibilityGuardBlocksNonOwner(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	var id uuid.UUID
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		id, err = insertEvidence(ctx, tx, h.A, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The system role bypasses RLS but holds no UPDATE privilege on user data (only SELECT of the
	// fan-out columns): nobody but the owner flips visibility, not even a fan-out job.
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'household' WHERE id = $1`, id)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("system visibility change: %v", err)
	}
}

func TestUsersVisibleWithinHousehold(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	ctx := context.Background()
	count := func(s scope.Scope) int {
		var n int
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(h.B); n != 2 {
		t.Errorf("B sees %d users, want 2", n)
	}
	if n := count(other.A); n != 2 {
		t.Errorf("other household sees %d users, want its own 2", n)
	}
}

func TestPooledConnectionDoesNotLeakScope(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	// One connection, so the second transaction certainly reuses the first one's session.
	pools, err := db.Open(ctx, d.AppDSN, d.SystemDSN, discard, db.Options{AppMaxConns: 1, SystemMaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pools.Close()

	var id uuid.UUID
	if err := pools.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		id, err = insertEvidence(ctx, tx, h.A, scope.Private)
		if err != nil {
			return err
		}
		// Simulate a bug: a session-level setting that would outlive the transaction.
		_, err = tx.Exec(ctx, `SELECT set_config('app.user_id', $1, false), set_config('app.household_id', $2, false)`,
			h.A.UserID.String(), h.ID.String())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pgx.BeginFunc(ctx, pools.App(), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE id = $1`, id).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("session-level scope survived connection release (AfterRelease RESET ALL missing)")
	}
}

func TestGuards(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	noop := func(pgx.Tx) error { return nil }
	if err := d.InScope(ctx, scope.Scope{UserID: uuid.New()}, noop); !errors.Is(err, scope.ErrInvalid) {
		t.Errorf("InScope with half scope: %v", err)
	}
	if err := d.AsSystem(ctx, "", noop); !errors.Is(err, db.ErrNoReason) {
		t.Errorf("AsSystem without reason: %v", err)
	}
	if err := db.CheckAppRole(ctx, d.App()); err != nil {
		t.Errorf("app role rejected: %v", err)
	}
	if err := db.CheckAppRole(ctx, d.System()); !errors.Is(err, db.ErrUnsafeRole) {
		t.Errorf("system role (BYPASSRLS) accepted as app: %v", err)
	}
	if _, err := db.Open(ctx, d.SystemDSN, d.SystemDSN, discard, db.Options{}); !errors.Is(err, db.ErrUnsafeRole) {
		t.Errorf("Open with BYPASSRLS app DSN: %v", err)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	d := dbtest.New(t)
	// The clone is already migrated; running again must be a no-op, not an error.
	if err := db.Migrate(context.Background(), d.OwnerDSN, dbtest.CoreFS(t), discard); err != nil {
		t.Fatal(err)
	}
}

func TestEvidenceKeyIsPerOwner(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	from, to := uuid.New(), uuid.New()
	link := func(s scope.Scope) error {
		return d.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id)
				VALUES ($1, $2, 'tax_item', $3, 'document', $4)`, s.UserID, s.HouseholdID, from, to)
			return err
		})
	}
	if err := link(h.A); err != nil {
		t.Fatal(err)
	}
	// B must not learn about A's private link from a duplicate-key error, and may link the same ids.
	if err := link(h.B); err != nil {
		t.Fatalf("B's own link for the same ids: %v", err)
	}
	var pgErr *pgconn.PgError
	if err := link(h.A); !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		t.Fatalf("A's duplicate link: %v", err)
	}
}

func TestSystemRoleCannotReadOrWriteContent(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	var id uuid.UUID
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		var err error
		id, err = insertEvidence(ctx, tx, h.A, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, sql string
		wantErr   string
	}{
		{"enumerate fan-out columns", `SELECT id, owner_id, household_id FROM evidence_links WHERE id = $1`, ""},
		{"read content", `SELECT from_kind FROM evidence_links WHERE id = $1`, "42501"},
		{"read whole rows", `SELECT * FROM documents WHERE id = $1`, "42501"},
		{"update", `UPDATE evidence_links SET role = 'x' WHERE id = $1`, "42501"},
		{"delete", `DELETE FROM evidence_links WHERE id = $1`, "42501"},
		{"rewrite the audit log", `UPDATE events SET depth = 1 WHERE id = $1`, "42501"},
		{"delete the mutation log", `DELETE FROM proposed_actions WHERE id = $1`, "42501"},
		{"fan-out job insert", `SELECT count(*) FROM river_job WHERE id = 0 AND $1::uuid IS NOT NULL`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, tc.sql, id)
				return err
			})
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != tc.wantErr {
				t.Fatalf("err = %v, want SQLSTATE %s", err, tc.wantErr)
			}
		})
	}
}

func TestCheckAppRoleRejectsOwner(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	// The owner is neither superuser nor BYPASSRLS, yet it owns every table and could switch FORCE
	// ROW LEVEL SECURITY off; a DATABASE_URL that differs from MIGRATE_DATABASE_URL only by a query
	// parameter must still be refused.
	if _, err := db.Open(ctx, d.OwnerDSN+"&application_name=x", d.SystemDSN, discard, db.Options{}); !errors.Is(err, db.ErrUnsafeRole) {
		t.Fatalf("Open with the owner as app role: %v", err)
	}
}

func TestAsSystemReportsReason(t *testing.T) {
	d := dbtest.New(t)
	var got []string
	pools, err := db.Open(context.Background(), d.AppDSN, d.SystemDSN, discard,
		db.Options{AppMaxConns: 1, SystemMaxConns: 1, OnSystem: func(r string) { got = append(got, r) }})
	if err != nil {
		t.Fatal(err)
	}
	defer pools.Close()
	if err := pools.AsSystem(context.Background(), "fan-out: test", func(pgx.Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "fan-out: test" {
		t.Fatalf("reasons = %v", got)
	}
}

func TestModuleAdaptersHideThePools(t *testing.T) {
	d := dbtest.New(t)
	for name, v := range map[string]any{"ForModule": d.ForModule(), "ScopedOnly": d.ScopedOnly()} {
		if _, ok := v.(interface{ System() *pgxpool.Pool }); ok {
			t.Errorf("%s exposes the system pool", name)
		}
		if _, ok := v.(interface{ App() *pgxpool.Pool }); ok {
			t.Errorf("%s exposes the app pool", name)
		}
	}
	if _, ok := d.ScopedOnly().(db.DB); ok {
		t.Error("ScopedOnly also offers AsSystem")
	}
}

func TestConcurrentMigrate(t *testing.T) {
	e := dbtest.NewUnmigrated(t)
	ctx := context.Background()
	// River takes no lock of its own; without Migrate's advisory lock all but one of these fail
	// with a duplicate pg_class row while creating River's tables.
	const n = 4
	errs := make(chan error, n)
	for range n {
		go func() { errs <- db.Migrate(ctx, e.OwnerDSN, dbtest.CoreFS(t), discard) }()
	}
	for range n {
		if err := <-errs; err != nil {
			t.Errorf("concurrent migrate: %v", err)
		}
	}
}

// SetScope passes the history actor (§9.55) next to the scope, transaction-local.
func TestSetScopeCarriesTheHistoryActor(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	run := uuid.New()
	ctx := history.With(context.Background(), history.New(history.Pipeline, run, "pipelines.run_rule"))
	var actor, gotRun, label string
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('lh.actor'), current_setting('lh.run_id'), current_setting('lh.run_label')`).
			Scan(&actor, &gotRun, &label)
	}); err != nil {
		t.Fatal(err)
	}
	if actor != "pipeline" || gotRun != run.String() || label != "pipelines.run_rule" {
		t.Fatalf("settings = %q %q %q", actor, gotRun, label)
	}
	if err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT current_setting('lh.actor'), current_setting('lh.run_id')`).Scan(&actor, &gotRun)
	}); err != nil {
		t.Fatal(err)
	}
	if actor != "" || gotRun != "" {
		t.Fatalf("no actor in context, settings = %q %q", actor, gotRun)
	}
}

// JIT stays off on both pools, also after RESET ALL on release: compiling a plan cost seconds on
// the production CPU for queries that run in milliseconds.
func TestPoolsRunWithoutJIT(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	ctx := context.Background()
	pools, err := db.Open(ctx, d.AppDSN, d.SystemDSN, discard, db.Options{AppMaxConns: 1, SystemMaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer pools.Close()
	for i := range 2 { // the second round reuses the released (RESET ALL) connection
		var app, sys string
		if err := pools.InScope(ctx, h.A, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SHOW jit`).Scan(&app)
		}); err != nil {
			t.Fatal(err)
		}
		if err := pools.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SHOW jit`).Scan(&sys)
		}); err != nil {
			t.Fatal(err)
		}
		if app != "off" || sys != "off" {
			t.Errorf("round %d: jit app=%s system=%s, want off", i, app, sys)
		}
	}
}
