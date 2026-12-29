package db_test

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// prodAt is the migration set of a database that already applied the given later versions but not
// the ones between cutoff and them (a branch merged after main deployed newer migrations).
func prodAt(t *testing.T, cutoff string, later ...string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(dbtest.CoreFS(t), "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		v, _, _ := strings.Cut(n, "_")
		keep := v <= cutoff
		for _, l := range later {
			keep = keep || v == l
		}
		if !keep {
			continue
		}
		b, err := fs.ReadFile(dbtest.CoreFS(t), n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

// Production applied main's 20261123080000/090000 before wave 2's older 20261123010000..060000
// existed: Migrate applies the missing older versions (goose allow-missing), and the rules
// migration's case-insensitive uniqueness survives rules the old case-sensitive key allowed.
func TestMigrateAppliesOlderMissingVersions(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20261122999999", "20261123080000", "20261123090000")))
	h := d.SeedHousehold(t)
	ctx := context.Background()
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO finance_rules (owner_id, household_id, field, op, value, category_key, status)
			VALUES ($1, $2, 'counterparty', 'equals', 'PAYPAL EUROPE', 'shopping.online', 'dismissed'),
			       ($1, $2, 'counterparty', 'equals', 'PayPal Europe', 'shopping.online', 'active'),
			       ($1, $2, 'counterparty', 'equals', 'paypal europe', 'shopping.online', 'suggested'),
			       ($1, $2, 'merchant', 'equals', 'paypal europe', 'shopping.online', 'suggested')`,
			h.A.UserID, h.A.HouseholdID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatalf("migrate with older missing versions: %v", err)
	}
	var rules []string
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT field || ':' || value || ':' || status FROM finance_rules ORDER BY field`)
		if err != nil {
			return err
		}
		rules, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(rules, ",") != "counterparty:PayPal Europe:active,merchant:paypal europe:suggested" {
		t.Fatalf("rules after migrate = %v", rules)
	}
	var missing int
	owner, err := pgx.Connect(ctx, d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM goose_db_version
		WHERE is_applied AND version_id BETWEEN 20261123010000 AND 20261123060000`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if missing != 6 {
		t.Fatalf("applied wave-2 versions = %d, want 6", missing)
	}
}

// beforeTaxVocabulary is the last version whose tax CHECKs are closed lists: from
// 20270204020000_tax_vocabulary_expand.sql on they are shapes and the tax system validates the
// values in Go (ADR 0006 §6), so the list tests below look at the database just before it.
const beforeTaxVocabulary = 20270204010000

// taxShapes are the CHECKs of the two columns once the vocabulary expand has run.
const (
	itemsShape = `CHECK (((length(category) <= 60) AND (category ~ '^([a-z]{2}:)?[a-z0-9_]+(\.[a-z0-9_]+)+$'::text)))`
	formsShape = `CHECK ((form ~ '^([a-z]{2}:)?[A-Za-z0-9][A-Za-z0-9_.-]{0,39}$'::text))`
)

// taxChecks returns the definitions of the two allowed-value lists the tax tracks extend.
func taxChecks(t *testing.T, ctx context.Context, dsn string) (items, forms string) {
	t.Helper()
	c, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)
	if err := c.QueryRow(ctx, `SELECT
		(SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'tax_items_category_check'),
		(SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname = 'tax_findings_form_check')`).Scan(&items, &forms); err != nil {
		t.Fatal(err)
	}
	return items, forms
}

func wantValues(t *testing.T, what, def string, in []string, out []string) {
	t.Helper()
	if strings.Contains(def, `"{`) {
		t.Errorf("%s: list folded into one value: %s", what, def)
	}
	for _, v := range in {
		if !strings.Contains(def, v) {
			t.Errorf("%s: %s missing: %s", what, v, def)
		}
	}
	for _, v := range out {
		if strings.Contains(def, v) {
			t.Errorf("%s: %s still there: %s", what, v, def)
		}
	}
}

// The medical migration ran before the older unterhalt one (out of order): both values end up in
// the lists whatever format the previous rebuild left them in, and the vocabulary expand then turns
// both lists into shapes.
func TestTaxChecksOutOfOrder(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20261220019999", "20261220030000")))
	ctx := context.Background()
	if err := db.Migrate(ctx, d.OwnerDSN, prodAt(t, "20270204019999"), discard); err != nil {
		t.Fatal(err)
	}
	items, forms := taxChecks(t, ctx, d.OwnerDSN)
	wantValues(t, "items", items, []string{"ag.unterhalt", "agb.krankheit", "agb.pflege", "wk.other"}, nil)
	wantValues(t, "forms", forms, []string{"Unterhalt", "AgB"}, nil)
	if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	if items, forms := taxChecks(t, ctx, d.OwnerDSN); items != itemsShape || forms != formsShape {
		t.Errorf("after the vocabulary expand: %s / %s", items, forms)
	}
}

// Review: rolling back the wave-c tax migrations restores usable lists (not one garbage value), and
// migrating up again adds the values back.
func TestTaxChecksRollback(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	pool, err := pgx.ParseConfig(d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDB(*pool)
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, dbtest.CoreFS(t), goose.WithAllowOutofOrder(true),
		goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20261220010000); err != nil {
		t.Fatalf("down: %v", err)
	}
	items, forms := taxChecks(t, ctx, d.OwnerDSN)
	wantValues(t, "items after down", items, []string{"wk.other", "35a.handwerker"}, []string{"ag.unterhalt", "agb.krankheit"})
	wantValues(t, "forms after down", forms, nil, []string{"Unterhalt", "AgB"})
	if _, err := p.UpTo(ctx, beforeTaxVocabulary); err != nil {
		t.Fatalf("up again: %v", err)
	}
	items, forms = taxChecks(t, ctx, d.OwnerDSN)
	wantValues(t, "items after up", items, []string{"ag.unterhalt", "agb.krankheit", "agb.pflege", "wk.other"}, nil)
	wantValues(t, "forms after up", forms, []string{"Unterhalt", "AgB"}, nil)
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up to the end: %v", err)
	}
	if items, forms := taxChecks(t, ctx, d.OwnerDSN); items != itemsShape || forms != formsShape {
		t.Errorf("after the vocabulary expand: %s / %s", items, forms)
	}
}

// The read-write MCP migration (§9.67) lands after wave g's 20270112*: on a database already at
// 20270112060000 a token from before keeps working read-only (allow_write defaults to false), and
// rolling back as the owner role (no BYPASSRLS) rewrites every member's MCP plans, not none of them.
func TestMCPWriteOnTopOfWaveG(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20270112060000")))
	ctx := context.Background()
	h := d.SeedHousehold(t)
	d.MustExec(t, h.A, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint)
		VALUES (lh_user_id(), lh_household_id(), 'old', decode(repeat('ab', 32), 'hex'), 'abcd')`)
	if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	cfg, err := pgx.ParseConfig(d.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDB(*cfg)
	defer sqlDB.Close()
	count := func(s scope.Scope, q string) int {
		t.Helper()
		var n int
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q).Scan(&n) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(h.A, `SELECT count(*) FROM mcp_tokens WHERE NOT allow_write`); n != 1 {
		t.Fatalf("read-only tokens after the migration = %d", n)
	}
	for _, s := range []scope.Scope{h.A, h.B} {
		d.MustExec(t, s, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin, origin_ref)
			VALUES (lh_user_id(), lh_household_id(), 'tasks.update', 'mcp', 'mcp_token:x')`)
	}
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, preContract(t), goose.WithAllowOutofOrder(true),
		goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 20270112060000); err != nil {
		t.Fatalf("down: %v", err)
	}
	for _, s := range []scope.Scope{h.A, h.B} {
		if n := count(s, `SELECT count(*) FROM proposed_actions WHERE owner_id = lh_user_id() AND origin = 'agent' AND origin_ref IS NULL`); n != 1 {
			t.Fatalf("plans kept as agent proposals = %d", n)
		}
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatalf("up again: %v", err)
	}
	if n := count(h.A, `SELECT count(*) FROM mcp_tokens WHERE NOT allow_write`); n != 1 {
		t.Fatalf("read-only tokens after up again = %d", n)
	}
}

// Token scopes (20270203120000) on a database with today's tokens: each keeps exactly what its
// flags allowed — allow_write becomes records:plan, records:apply and jobs:run, allow_mail
// mail:read:self — every member's row is rewritten (the owner role has no BYPASSRLS), all are
// interactive, and the flags stay equal to the scopes afterwards.
func TestMCPTokenScopesKeepTheRights(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(prodAt(t, "20270203110000")))
	ctx := context.Background()
	h := d.SeedHousehold(t)
	d.MustExec(t, h.A, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint, allow_write, allow_mail)
		VALUES (lh_user_id(), lh_household_id(), 'rw', decode(repeat('ab', 32), 'hex'), 'abcd', true, false),
		       (lh_user_id(), lh_household_id(), 'mail', decode(repeat('cd', 32), 'hex'), 'cdef', false, true)`)
	d.MustExec(t, h.B, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint)
		VALUES (lh_user_id(), lh_household_id(), 'ro', decode(repeat('ef', 32), 'hex'), 'efab')`)
	if err := db.Migrate(ctx, d.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, s := range []scope.Scope{h.A, h.B} {
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT name, array_to_string(scopes, ' ') || ' ' || mode FROM mcp_tokens WHERE owner_id = lh_user_id()`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var n, v string
				if err := rows.Scan(&n, &v); err != nil {
					return err
				}
				got[n] = v
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{"rw": "records:read records:plan records:apply jobs:run interactive",
		"mail": "records:read mail:read:self interactive", "ro": "records:read interactive"}
	for n, w := range want {
		if got[n] != w {
			t.Errorf("%s = %q, want %q", n, got[n], w)
		}
	}
	err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE mcp_tokens SET allow_write = false WHERE name = 'rw'`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "mcp_tokens_scopes_check") {
		t.Fatalf("flags apart from the scopes = %v", err)
	}
}
