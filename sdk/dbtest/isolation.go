package dbtest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// InsertFunc inserts one row owned by s with the given visibility and returns its id.
type InsertFunc func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error)

// ReadFunc reports whether the row id is visible in tx (whose scope the caller set).
type ReadFunc func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error)

// IsolationOption adjusts AssertIsolation.
type IsolationOption func(*isolationOpts)

type isolationOpts struct{ privateOnly bool }

// PrivateOnly is for tables constrained to visibility='private' (mail, §9.11): the household
// variant is skipped, and inserting a household row is expected to fail.
func PrivateOnly() IsolationOption { return func(o *isolationOpts) { o.privateOnly = true } }

// AssertIsolation checks the §9.1 contract for one table: A's private row is visible to A and
// to nobody else (B, a scope from another household, no scope at all, a pooled connection
// reused after A); A's household row is visible to B.
func AssertIsolation(t testing.TB, d *DB, insertAsA InsertFunc, readAsB ReadFunc, opts ...IsolationOption) {
	t.Helper()
	var o isolationOpts
	for _, opt := range opts {
		opt(&o)
	}
	ctx := context.Background()
	h := d.SeedHousehold(t)
	stranger := d.SeedHousehold(t).A

	insert := func(v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
			var err error
			id, err = insertAsA(ctx, tx, h.A, v)
			return err
		})
		return id, err
	}
	visible := func(s *scope.Scope, id uuid.UUID) bool {
		t.Helper()
		var ok bool
		fn := func(tx pgx.Tx) error {
			var err error
			ok, err = readAsB(ctx, tx, id)
			return err
		}
		var err error
		if s == nil {
			err = d.Unscoped(ctx, fn)
		} else {
			err = d.InScope(ctx, *s, fn)
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return ok
	}

	priv, err := insert(scope.Private)
	if err != nil {
		t.Fatalf("insert private row as A: %v", err)
	}
	if !visible(&h.A, priv) {
		t.Errorf("A cannot read own private row")
	}
	if visible(&h.B, priv) {
		t.Errorf("B can read A's private row")
	}
	if visible(&stranger, priv) {
		t.Errorf("user of another household can read A's private row")
	}
	if visible(nil, priv) {
		t.Errorf("unscoped transaction can read A's private row")
	}
	// The app pool has few connections, so this read very likely reuses A's connection.
	_ = visible(&h.A, priv)
	if visible(nil, priv) {
		t.Errorf("reused pooled connection leaks A's scope")
	}

	shared, err := insert(scope.Household)
	if o.privateOnly {
		if err == nil {
			t.Errorf("private-only table accepted a household row")
		}
		return
	}
	if err != nil {
		t.Fatalf("insert household row as A: %v", err)
	}
	if !visible(&h.B, shared) {
		t.Errorf("B cannot read A's household row")
	}
	if visible(&stranger, shared) {
		t.Errorf("user of another household can read A's household row")
	}
	if visible(nil, shared) {
		t.Errorf("unscoped transaction can read A's household row")
	}
}

// PlatformAllowlist lists tables that legitimately have no owner_id. Two kinds are allowed by
// name instead: River's own river_* tables (their args carry ids only, §9.2) and the migration
// ledgers, goose_db_version and every pack's and plugin's goose_<kind>_<id>_version
// (db.IsLedgerTable, ADR 0003 §7). Modules pass their own extra entries to SchemaRLSCheck, each
// with a reason.
var PlatformAllowlist = map[string]string{
	"llm_usage":     "daily LLM spend per household (system role only); no owner, no content",
	"fx_rates":      "public ECB euro reference rates (§9.53); no owner, no household data",
	"households":    "RLS by id = lh_household_id()",
	"users":         "RLS by household_id; no owner column",
	"auth_sessions": "login sessions (AUTH_MODE=login): id hash -> user, read before a scope exists; system role only, no app grant",
}

// SchemaRLSCheck fails for every public table that has owner_id but lacks ENABLE + FORCE RLS and a
// policy for SELECT and for each of INSERT, UPDATE, DELETE that lifeholder_app is granted (an
// append-only table such as events revokes UPDATE/DELETE instead of writing deny policies), and
// for every table without owner_id that is not in PlatformAllowlist or allowlist.
//
// It also checks the privileges around RLS (§9.1): the BYPASSRLS system role holds no write and
// no whole-table SELECT on any owner_id table (column-level SELECT of the fan-out columns only),
// and neither app nor system can write the migration bookkeeping tables (every ledger and
// river_migration).
func SchemaRLSCheck(t testing.TB, d *DB, allowlist map[string]string) {
	t.Helper()
	ctx := context.Background()
	type table struct {
		name           string
		hasOwner       bool
		enabled, force bool
		cmds           []string
		granted        []string // commands lifeholder_app holds privileges for
		system         []string // table-level commands lifeholder_system holds privileges for
	}
	var tables []table
	err := d.AsSystem(ctx, "dbtest schema check", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.relname,
			       EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'owner_id' AND NOT a.attisdropped),
			       c.relrowsecurity, c.relforcerowsecurity,
			       COALESCE((SELECT array_agg(DISTINCT p.polcmd::text) FROM pg_policy p WHERE p.polrelid = c.oid), '{}'),
			       ARRAY(SELECT cmd FROM unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE']) AS cmd
			              WHERE has_table_privilege('lifeholder_app', c.oid, cmd)),
			       ARRAY(SELECT cmd FROM unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE']) AS cmd
			              WHERE has_table_privilege('lifeholder_system', c.oid, cmd))
			  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
			 ORDER BY c.relname`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var tb table
			if err := rows.Scan(&tb.name, &tb.hasOwner, &tb.enabled, &tb.force, &tb.cmds, &tb.granted, &tb.system); err != nil {
				return err
			}
			tables = append(tables, tb)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("schema check query: %v", err)
	}
	if len(tables) == 0 {
		t.Fatal("schema check found no tables")
	}
	for _, tb := range tables {
		ledger := db.IsLedgerTable(tb.name)
		if ledger || tb.name == "river_migration" {
			if w := writes(tb.granted); len(w) > 0 {
				t.Errorf("table %s: lifeholder_app may %s migration bookkeeping", tb.name, strings.Join(w, ", "))
			}
			if w := writes(tb.system); len(w) > 0 {
				t.Errorf("table %s: lifeholder_system may %s migration bookkeeping", tb.name, strings.Join(w, ", "))
			}
		}
		if tb.hasOwner && len(tb.system) > 0 {
			t.Errorf("table %s: lifeholder_system (BYPASSRLS) holds %s; it may only SELECT (id, owner_id, household_id)",
				tb.name, strings.Join(tb.system, ", "))
		}
		_, allowed := PlatformAllowlist[tb.name]
		allowed = allowed || strings.HasPrefix(tb.name, "river_") || ledger
		if _, ok := allowlist[tb.name]; ok {
			allowed = true
		}
		if !tb.hasOwner {
			if !allowed {
				t.Errorf("table %s has no owner_id and is not allowlisted", tb.name)
			}
			continue
		}
		if !tb.enabled || !tb.force {
			t.Errorf("table %s: RLS enabled=%v forced=%v", tb.name, tb.enabled, tb.force)
		}
		if missing := missingCommands(tb.cmds, tb.granted); len(missing) > 0 {
			t.Errorf("table %s: no RLS policy for %s", tb.name, strings.Join(missing, ", "))
		}
	}
}

func writes(cmds []string) []string {
	var out []string
	for _, c := range cmds {
		if c != "SELECT" {
			out = append(out, c)
		}
	}
	return out
}

// missingCommands maps pg_policy.polcmd codes (r=SELECT a=INSERT w=UPDATE d=DELETE *=ALL).
func missingCommands(cmds, granted []string) []string {
	has := map[string]bool{}
	for _, c := range cmds {
		has[c] = true
	}
	if has["*"] {
		return nil
	}
	var missing []string
	for _, c := range []struct{ code, name string }{{"r", "SELECT"}, {"a", "INSERT"}, {"w", "UPDATE"}, {"d", "DELETE"}} {
		needed := c.name == "SELECT" || slices.Contains(granted, c.name)
		if needed && !has[c.code] {
			missing = append(missing, c.name)
		}
	}
	return missing
}

// MustExec runs a statement in scope s and fails the test on error.
func (d *DB) MustExec(t testing.TB, s scope.Scope, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	}); err != nil {
		t.Fatalf("exec %q: %v", firstLine(sql), err)
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return fmt.Sprint(s)
}
