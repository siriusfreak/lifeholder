package tax

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
)

// The contract release on a database in the reference deployment's shape (roadmap T10): rule ids in
// both forms, a year the previous release created without its unit, payslips in the old shape, a
// plan of the release before the quorum, and a household whose settings that release's start never
// filled. While any row would break the contract the preflight refuses with every problem named and
// the database stays the previous release's (its constraints in place); once the previous release's
// start has filled and linked what it fills, every contract migration applies and every row satisfies
// the new constraints.
func TestContractOnTheOwnersShape(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t)))
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	super := superDB(t, d)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := super.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// The year 2025 as this release's code wrote it on the previous schema (with its unit), and its rows.
	var year string
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		year = y.ID.String()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id, rule_version, key, severity, form)
		VALUES ($1, $2, 'household', $3, 'de:R010', 'v', 'q', 'info', 'N'), ($1, $2, 'household', $3, 'R021', 'v', 'bare', 'info', 'N'),
		       ($4, $2, 'private', $3, 'R021', 'v', 'mine', 'info', 'N')`, a.UserID, a.HouseholdID, year, b.UserID)
	exec(`INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, category, description, amount, status, origin, origin_key)
		VALUES ($1, $2, 'household', $3, 'wk.arbeitsmittel', 'x', 1, 'suggested', 'rule:R013', 'transaction:1'),
		       ($1, $2, 'household', $3, 'wk.arbeitsmittel', 'y', 1, 'suggested', 'rule:de:R013', 'transaction:2')`,
		a.UserID, a.HouseholdID, year)
	// The previous release's own writes: a year without its unit (ON CONFLICT DO NOTHING), a payslip
	// with the German columns only (the T3 trigger fills its figures), a plan with needs_second alone.
	exec(`INSERT INTO tax_years (owner_id, household_id, visibility, year) VALUES ($1, $2, 'household', 2024) ON CONFLICT DO NOTHING`,
		a.UserID, a.HouseholdID)
	exec(`INSERT INTO documents (id, owner_id, household_id, visibility, title, blob_key, sha256, mime_type, size_bytes, source, status)
		VALUES (gen_random_uuid(), $1, $2, 'private', 'Lohnabrechnung', gen_random_uuid(), sha256('x'), 'application/pdf', 1, 'upload', 'extracted')`,
		a.UserID, a.HouseholdID)
	exec(`INSERT INTO payslips (owner_id, household_id, visibility, document_id, employer, period, gross, tax_gross, lohnsteuer,
			kv, pv, rv, av, net, tax_class, parser)
		SELECT $1, $2, 'private', id, 'Muster GmbH', '2025-03-01', 5000, 5000, 900, 400, 90, 465, 65, 3080, 3, 'datev'
		FROM documents WHERE owner_id = $1`, a.UserID, a.HouseholdID)
	exec(`INSERT INTO proposed_actions (owner_id, household_id, visibility, action_kind, params, origin, diff, risk_class,
			risk_reasons, approval, needs_second, shared, expires_at)
		VALUES ($1, $2, 'private', 'tasks.update', '{}', 'chat', '[]', 'C3', '{shared_record,second_approval}', 'human_in_app',
			true, true, now() + interval '7 days')`, a.UserID, a.HouseholdID)

	migrate := func() error {
		return db.Migrate(ctx, d.OwnerDSN, migrations.FS, slog.New(slog.DiscardHandler))
	}
	// The households' settings are still empty (dbtest seeds them so on this schema) and 2024 has no unit.
	err := migrate()
	if err == nil || !strings.Contains(err.Error(), "1 tax year(s) without a tax unit") ||
		!strings.Contains(err.Error(), "1 household(s) without a country or time zone") ||
		strings.Contains(err.Error(), "payslip") {
		t.Fatalf("the contract over unfilled rows = %v", err)
	}
	var old bool
	if err := super.QueryRow(ctx, oldYearUniqueSQL).Scan(&old); err != nil || !old {
		t.Fatalf("a refused contract dropped the old uniqueness: %v %v", old, err)
	}
	// A payslip whose figures someone changed by hand is refused too.
	exec(`UPDATE payslips SET figures = figures || '{"de:kv": 1}'`)
	if err := migrate(); err == nil || !strings.Contains(err.Error(), "1 payslip(s) and 0 wage certificate(s)") {
		t.Fatalf("the contract over a payslip whose figures differ = %v", err)
	}
	exec(`UPDATE payslips SET figures = figures || '{"de:kv": 400.00}'`)

	// What the previous release's start fills: the settings (identity) and the units (tax).
	exec(`UPDATE households SET country = 'DE', timezone = 'Europe/Berlin' WHERE id = $1`, a.HouseholdID)
	if err := BackfillUnits(ctx, d, discard); err != nil {
		t.Fatal(err)
	}
	if err := migrate(); err != nil {
		t.Fatalf("the contract: %v", err)
	}
	d.AppPool().Reset()

	var bare, unlinked, legacy, uniques int
	if err := super.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM tax_findings WHERE rule_id !~ ':') + (SELECT count(*) FROM tax_items WHERE origin ~ '^rule:R'),
			(SELECT count(*) FROM tax_years WHERE tax_unit_id IS NULL),
			(SELECT count(*) FROM proposed_actions WHERE approvals_needed = 1 AND vetoes_needed = 1 AND approvers = ARRAY[$1::uuid]),
			(SELECT count(*) FROM pg_constraint WHERE conname = 'tax_years_owner_id_year_key')
				+ (SELECT count(*) FROM pg_class WHERE relname = 'tax_years_household_year_idx')`, b.UserID).
		Scan(&bare, &unlinked, &legacy, &uniques); err != nil {
		t.Fatal(err)
	}
	if bare != 0 || unlinked != 0 || legacy != 1 || uniques != 0 {
		t.Errorf("after the contract: %d bare ids, %d years without a unit, %d legacy plans with their quorum, %d old uniques",
			bare, unlinked, legacy, uniques)
	}
	// The engine reads the old payslip from its figures and evaluates the years as before.
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	src := &fakeSources{}
	svc := withModules(NewService(d, events.NewOutbox(catalog, &recordingInserter{}, clk), Sources{Wages: src, Capital: src}, clk, discard))
	for _, y := range []int{2025} {
		if _, err := svc.Snapshot(ctx, a, y); err != nil {
			t.Errorf("snapshot %d after the contract: %v", y, err)
		}
	}
	var lst string
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT figures->>'de:lohnsteuer' FROM payslips`).Scan(&lst)
	}); err != nil || lst != "900" && lst != "900.00" {
		t.Errorf("the old payslip's Lohnsteuer = %q %v", lst, err)
	}
}

// superDB connects to the test database as the server's superuser (no RLS), for the rows a release
// leaves that no member scope may write.
func superDB(t testing.TB, d *dbtest.DB) *pgx.Conn {
	t.Helper()
	u, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + d.Name
	conn, err := pgx.Connect(context.Background(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}
