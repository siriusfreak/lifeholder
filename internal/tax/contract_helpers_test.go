package tax

import (
	"context"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// contractFrom is the first migration of the contract release (T10, ADR 0011 §1).
const contractFrom = "20270204230000"

// preContract is the core ledger without the contract release's files: the schema the previous
// release ran on, where a tax year could exist without its unit and a rule id bare.
func preContract(t testing.TB) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if v, _, _ := strings.Cut(n, "_"); v >= contractFrom {
			continue
		}
		b, err := fs.ReadFile(migrations.FS, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

// seedCouple is dbtest.SeedHousehold (two logins, Russian) as identity's start leaves it since
// persons exist: an adult person per login, each written in its own scope, and the two married, a
// relationship A entered (confirmed). The German tax code computes it as the couple a household of
// two logins always was; a tax year is written with its unit (tax_years.tax_unit_id is NOT NULL
// since the contract release), which needs the persons.
func seedCouple(t testing.TB, d *dbtest.DB) dbtest.Household {
	t.Helper()
	h := d.SeedHousehold(t)
	ctx := context.Background()
	persons := map[scope.Scope]string{}
	for _, s := range []scope.Scope{h.A, h.B} {
		var id string
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
				SELECT $1, $2, $1, 'adult', COALESCE(NULLIF(display_name, ''), 'member') FROM users WHERE id = $1 RETURNING id`,
				s.UserID, s.HouseholdID).Scan(&id)
		}); err != nil {
			t.Fatalf("seed person: %v", err)
		}
		persons[s] = id
	}
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind, source,
			confirmed_at, confirmed_by) VALUES ($1, $2, $3, $4, 'married', 'user', now(), $1)`,
			h.A.UserID, h.A.HouseholdID, persons[h.A], persons[h.B])
		return err
	}); err != nil {
		t.Fatalf("seed relationship: %v", err)
	}
	return h
}
