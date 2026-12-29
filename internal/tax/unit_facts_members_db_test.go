package tax

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// T9b, owner decision #27: a member's shared aggregates are visible to the members of the tax unit only, not to
// the whole household (migrations/20270204220000_tax_unit_facts_members.sql). A household of three: A and B are
// married, C lives with them. Today the engine keeps one unit per household year, which holds all three; the
// test links the year to a stored unit of A and B only, as a household with several units will (multi-unit, T10).

// newUnitFactsThree is the fixture of three adults with A and B married and the 2025 year linked to a unit of A
// and B; C is in the household but not in the unit.
func newUnitFactsThree(t *testing.T) (*unitFactsFixture, scope.Scope, uuid.UUID) {
	t.Helper()
	f := &unitFactsFixture{unitsFixture: newUnitsFixture(t, 3), jobs: &recordingInserter{}}
	f.a, f.b = f.hh.Adults[0], f.hh.Adults[1]
	c := f.hh.Adults[2]
	f.relate(t, f.hh.AdultPersons[0], f.hh.AdultPersons[1], "married", false)
	f.svc.jobs = f.jobs
	f.svc.unitNeedsFor = func(year int) []taxsys.FactRequest {
		if year != 2025 {
			return nil
		}
		return []taxsys.FactRequest{taxsys.On(taxsys.FactBalancesAt, unitJan)}
	}
	if err := f.svc.UseFactSources(BalanceFacts{Bank: scopedBank{f.db}}); err != nil {
		t.Fatal(err)
	}
	f.evaluate(t, f.a) // the year and the household's derived unit
	ctx := context.Background()
	var unit uuid.UUID
	if err := f.db.InScope(ctx, f.a, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
			VALUES ($1, $2, 'household', 'DE', $3) RETURNING id`, f.a.UserID, f.a.HouseholdID, UnitCouple).Scan(&unit); err != nil {
			return err
		}
		for i, role := range []string{UnitRoleTaxpayer, UnitRoleSpouse} {
			if _, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, visibility, tax_unit_id, person_id, role)
				VALUES ($1, $2, 'household', $3, $4, $5)`, f.a.UserID, f.a.HouseholdID, unit, f.hh.AdultPersons[i], role); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `UPDATE tax_years SET tax_unit_id = $1 WHERE year = 2025`, unit)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return f, c, unit
}

func TestUnitFactsOnlyUnitMembers(t *testing.T) {
	f, c, unit := newUnitFactsThree(t)
	ctx := context.Background()
	f.account(t, f.b, scope.Private, "savings", "S", "10.00")

	// B opts in for the unit and B's own job writes the aggregate (the share row and the fact as the service
	// writes them; SetUnitSharing would relink the year to the derived unit of all three).
	if err := f.db.InScope(ctx, f.b, func(tx pgx.Tx) error {
		_, err := insertUnitShare(ctx, tx, f.b, unit)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if run, err := f.svc.RefreshUnitFacts(ctx, f.b); err != nil || run.Written != 1 {
		t.Fatalf("B's refresh: %+v %v", run, err)
	}

	// A, a member, reads it; C, who is not, reads nothing: not through the table, not with the
	// visibility filter, not through the service.
	if n := f.count(t, f.a, `SELECT count(*) FROM tax_unit_facts WHERE owner_id = $1`, f.b.UserID); n != 1 {
		t.Errorf("A reads %d of B's aggregates", n)
	}
	if n := f.count(t, f.b, `SELECT count(*) FROM tax_unit_facts WHERE owner_id = $1`, f.b.UserID); n != 1 {
		t.Errorf("B reads %d own aggregates", n)
	}
	if n := f.count(t, c, `SELECT count(*) FROM tax_unit_facts`); n != 0 {
		t.Errorf("C reads %d aggregates of a unit C is not in", n)
	}
	if n := f.count(t, c, `SELECT count(*) FROM tax_unit_facts WHERE visibility = 'household' AND tax_unit_id = $1`, unit); n != 0 {
		t.Errorf("C reads %d shared aggregates", n)
	}
	if facts, err := f.svc.UnitFacts(ctx, f.a, 2025); err != nil || len(facts) != 1 || facts[0].OwnerID != f.b.UserID {
		t.Errorf("A's unit facts: %+v %v", facts, err)
	}
	if facts, err := f.svc.UnitFacts(ctx, c, 2025); err != nil || len(facts) != 0 {
		t.Errorf("C's unit facts: %+v %v", facts, err)
	}
	// Who shares stays household-visible: C's card lists A and B, B sharing, but no figures' time and no
	// switch for C.
	sh, err := f.svc.UnitSharing(ctx, c, 2025)
	if err != nil || !sh.Available || sh.UnitID != unit || len(sh.Members) != 2 {
		t.Fatalf("C's sharing: %+v %v", sh, err)
	}
	for _, m := range sh.Members {
		if m.Me || m.ComputedAt != nil || m.Shared != (m.UserID == f.b.UserID) {
			t.Errorf("C sees member %+v", m)
		}
	}

	// C's evaluation reads no aggregate and gets no core:PRIV01 (no opt-in would change what C reads); A's has B's
	// aggregate and none either.
	sys, err := f.svc.system(2025)
	if err != nil {
		t.Fatal(err)
	}
	yearID := f.yearID(t, c)
	if st, err := f.svc.readUnitFactsState(ctx, c, sys, 2025, yearID); err != nil || len(st.facts) != 0 || len(st.drafts(2025)) != 0 {
		t.Errorf("C's state: %+v %v", st, err)
	}
	if st, err := f.svc.readUnitFactsState(ctx, f.a, sys, 2025, yearID); err != nil || len(st.facts) != 1 || len(st.drafts(2025)) != 0 {
		t.Errorf("A's state: %+v %v", st, err)
	}

	// C cannot opt in for a unit C is not in: the service refuses (as before) and so does the database.
	if _, err := f.svc.UnitSharing(ctx, c, 2025); err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, c, func(tx pgx.Tx) error {
		_, err := insertUnitShare(ctx, tx, c, unit)
		return err
	})
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != "23514" {
		t.Errorf("C's opt-in for a unit C is not in: %v", err)
	}
	// Nor change, through UPDATE or DELETE, what C cannot read.
	if n := f.count(t, c, `WITH d AS (DELETE FROM tax_unit_facts WHERE owner_id = $1 RETURNING 1) SELECT count(*) FROM d`,
		f.b.UserID); n != 0 {
		t.Errorf("C deleted %d of B's aggregates", n)
	}

	// Opting out still deletes B's aggregates, and A reads none afterwards.
	if err := f.db.InScope(ctx, f.b, func(tx pgx.Tx) error {
		_, err := deleteUnitShare(ctx, tx, f.b, unit)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, f.a, `SELECT count(*) FROM tax_unit_facts`); n != 0 {
		t.Errorf("A reads %d aggregates after B's opt-out", n)
	}
}

// The owner's household (one couple unit with both members) reads exactly what it read before T9b: covered by the
// two-member tests of unit_facts_db_test.go, which run unchanged. Here the same for a household of three in one
// unit, the shape the engine stores today: every member reads the others' shared aggregates.
func TestUnitFactsHouseholdUnitUnchanged(t *testing.T) {
	f := &unitFactsFixture{unitsFixture: newUnitsFixture(t, 3), jobs: &recordingInserter{}}
	f.a, f.b = f.hh.Adults[0], f.hh.Adults[1]
	c := f.hh.Adults[2]
	f.svc.jobs = f.jobs
	f.svc.unitNeedsFor = func(int) []taxsys.FactRequest {
		return []taxsys.FactRequest{taxsys.On(taxsys.FactBalancesAt, unitJan)}
	}
	if err := f.svc.UseFactSources(BalanceFacts{Bank: scopedBank{f.db}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f.account(t, c, scope.Private, "savings", "S", "10.00")
	if _, err := f.svc.SetUnitSharing(ctx, c, 2025, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.RefreshUnitFacts(ctx, c); err != nil {
		t.Fatal(err)
	}
	for _, sc := range []scope.Scope{f.a, f.b} {
		if facts, err := f.svc.UnitFacts(ctx, sc, 2025); err != nil || len(facts) != 1 || facts[0].OwnerID != c.UserID {
			t.Errorf("%s reads %+v %v", sc.UserID, facts, err)
		}
	}
}

func (f *unitFactsFixture) yearID(t *testing.T, sc scope.Scope) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		y, err := findYear(context.Background(), tx, 2025, false)
		id = y.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}
