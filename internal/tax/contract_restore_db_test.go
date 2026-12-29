package tax

import (
	"context"
	"log/slog"
	"testing"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The contract release's rollback is a restore of the dump taken before it, over the live database
// (pg_restore --clean --if-exists). That drops and recreates
// what the dump holds and leaves behind what the contract created and the dump does not know: the
// guard functions of 20270204230600. The next upgrade must apply over them, not stop at the last file
// with the other six contract files already applied.
func TestContractAppliesAgainAfterARestore(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t)))
	super := superDB(t, d)
	var owner string
	if err := super.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE tablename = 'tax_units'`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	// What a restore leaves of the first upgrade (stale bodies: the restore never touches them).
	for _, q := range []string{
		`CREATE FUNCTION lh_tax_unit_plan_approved_by(p_plan uuid, p_author uuid, p_author_approved_at timestamptz, p_who uuid)
			RETURNS boolean LANGUAGE sql STABLE AS $$ SELECT false $$`,
		`CREATE FUNCTION lh_guard_tax_unit_member() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`CREATE FUNCTION lh_guard_tax_unit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$`,
		`ALTER FUNCTION lh_tax_unit_plan_approved_by(uuid, uuid, timestamptz, uuid) OWNER TO ` + owner,
		`ALTER FUNCTION lh_guard_tax_unit_member() OWNER TO ` + owner,
		`ALTER FUNCTION lh_guard_tax_unit() OWNER TO ` + owner,
	} {
		if _, err := super.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.Migrate(ctx, d.OwnerDSN, migrations.FS, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("the contract over a restored dump: %v", err)
	}
	// The guards are this release's, not the leftovers.
	var guarded int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM pg_proc WHERE proname IN ('lh_guard_tax_unit_member', 'lh_guard_tax_unit')
			AND prosrc LIKE '%a stored unit never changes%'`).Scan(&guarded); err != nil || guarded != 2 {
		t.Fatalf("guard functions after the contract: %d of 2 are this release's (%v)", guarded, err)
	}
	var triggers int
	if err := super.QueryRow(ctx, `SELECT count(*) FROM pg_trigger WHERE tgname IN ('tax_unit_members_guard', 'tax_units_guard')`).
		Scan(&triggers); err != nil || triggers != 2 {
		t.Fatalf("guard triggers after the contract: %d (%v)", triggers, err)
	}
}
