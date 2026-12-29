package tax

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// unitsFixture is a household of n adults with persons (dbtest.SeedHouseholdN) and a tax service.
type unitsFixture struct {
	db  *dbtest.DB
	hh  dbtest.HouseholdN
	svc *Service
}

func newUnitsFixture(t *testing.T, adults int, opts ...dbtest.Option) *unitsFixture {
	t.Helper()
	d := dbtest.New(t, opts...)
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	src := &fakeSources{}
	svc := withModules(NewService(d, events.NewOutbox(catalog, &recordingInserter{}, clk), Sources{Wages: src, Capital: src}, clk, discard))
	return &unitsFixture{db: d, hh: d.SeedHouseholdN(t, adults, 0), svc: svc}
}

func (f *unitsFixture) exec(t *testing.T, sc scope.Scope, q string, args ...any) {
	t.Helper()
	if err := f.db.InScope(context.Background(), sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), q, args...)
		return err
	}); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// relate writes a relationship between persons a and b in the owner's scope; migrated leaves it
// waiting for its confirmation.
func (f *unitsFixture) relate(t *testing.T, a, b uuid.UUID, kind string, migrated bool) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	owner := f.hh.Adults[0]
	source, confirmed := "user", "now()"
	if migrated {
		source, confirmed = "migrated", "NULL"
	}
	if err := f.db.InScope(context.Background(), owner, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind,
			source, confirmed_at, confirmed_by) VALUES ($1, $2, $3, $4, $5, $6, `+confirmed+`, CASE WHEN $6 = 'user' THEN $1::uuid END)
			RETURNING id`, owner.UserID, owner.HouseholdID, a, b, kind, source).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// oldYear inserts a year as the previous release does (ON CONFLICT DO NOTHING, no unit), with a tax
// person row for every adult; it reports whether the year was inserted.
func (f *unitsFixture) oldYear(t *testing.T, year int) bool {
	t.Helper()
	var inserted bool
	owner := f.hh.Adults[0]
	if err := f.db.InScope(context.Background(), owner, func(tx pgx.Tx) error {
		tag, err := tx.Exec(context.Background(), `INSERT INTO tax_years (owner_id, household_id, visibility, year)
			VALUES ($1, $2, 'household', $3) ON CONFLICT DO NOTHING`, owner.UserID, owner.HouseholdID, year)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		inserted = true
		for _, a := range f.hh.Adults {
			if _, err := tx.Exec(context.Background(), `INSERT INTO tax_persons (owner_id, household_id, visibility, tax_year_id, user_id)
				SELECT $1, $2, 'household', id, $3 FROM tax_years WHERE household_id = $2 AND year = $4`,
				owner.UserID, owner.HouseholdID, a.UserID, year); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return inserted
}

// storedUnit is a year's stored unit as one member sees it.
type storedUnit struct {
	id      uuid.UUID
	kind    string
	members map[uuid.UUID]string // person → role
	persons int                  // tax persons of the year linked to their person
	rows    int                  // tax persons of the year
}

func (f *unitsFixture) unitOf(t *testing.T, sc scope.Scope, year int) storedUnit {
	t.Helper()
	u := storedUnit{members: map[uuid.UUID]string{}}
	ctx := context.Background()
	if err := f.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var unit *uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT tax_unit_id FROM tax_years WHERE household_id = $1 AND year = $2 AND visibility = 'household'`,
			sc.HouseholdID, year).Scan(&unit); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE p.person_id IS NOT NULL), count(*) FROM tax_persons p
			JOIN tax_years y ON y.id = p.tax_year_id WHERE y.household_id = $1 AND y.year = $2`, sc.HouseholdID, year).
			Scan(&u.persons, &u.rows); err != nil {
			return err
		}
		if unit == nil {
			return nil
		}
		u.id = *unit
		if err := tx.QueryRow(ctx, `SELECT kind FROM tax_units WHERE id = $1`, u.id).Scan(&u.kind); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT person_id, role FROM tax_unit_members WHERE tax_unit_id = $1`, u.id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p uuid.UUID
			var role string
			if err := rows.Scan(&p, &role); err != nil {
				return err
			}
			u.members[p] = role
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return u
}

func (f *unitsFixture) backfill(t *testing.T) {
	t.Helper()
	if err := BackfillUnits(context.Background(), f.db, discard); err != nil {
		t.Fatal(err)
	}
}

func (f *unitsFixture) unitCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), f.hh.Adults[0], func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM tax_units`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestUnitsBackfillCouple: the reference household (two members, the migrated marriage, years the
// previous release created) gets exactly one de:couple unit, every year and tax person linked, the
// first member the taxpayer; the backfill is idempotent, and a year the previous release creates on
// the migrated database afterwards is no duplicate and is linked at the next start.
func TestUnitsBackfillCouple(t *testing.T) {
	f := newUnitsFixture(t, 2, dbtest.WithMigrations(preContract(t))) // years without a unit exist only before the contract
	a, b := f.hh.AdultPersons[0], f.hh.AdultPersons[1]
	f.relate(t, a, b, partnerMarried, true)
	for _, y := range []int{2024, 2025} {
		if !f.oldYear(t, y) {
			t.Fatalf("year %d not created", y)
		}
	}
	f.backfill(t)
	f.backfill(t)
	if n := f.unitCount(t); n != 1 {
		t.Fatalf("%d units, want 1", n)
	}
	first := f.unitOf(t, f.hh.Adults[1], 2024)
	for _, y := range []int{2024, 2025} {
		u := f.unitOf(t, f.hh.Adults[1], y)
		if u.id != first.id || u.kind != UnitCouple || u.members[a] != UnitRoleTaxpayer || u.members[b] != UnitRoleSpouse ||
			len(u.members) != 2 || u.persons != 2 || u.rows != 2 {
			t.Errorf("%d: %+v", y, u)
		}
	}
	// The previous release after a rollback: the same year is no duplicate, a new one is linked later.
	if f.oldYear(t, 2025) {
		t.Error("the previous release created a second 2025")
	}
	if !f.oldYear(t, 2026) {
		t.Fatal("2026 not created")
	}
	if u := f.unitOf(t, f.hh.Adults[0], 2026); u.id != uuid.Nil {
		t.Fatalf("2026 linked before the start: %+v", u)
	}
	f.backfill(t)
	if u := f.unitOf(t, f.hh.Adults[0], 2026); u.id != first.id || u.persons != 2 {
		t.Errorf("2026 after the start: %+v", u)
	}
	if n := f.unitCount(t); n != 1 {
		t.Errorf("%d units after the second start, want 1", n)
	}
	// The computation is joint, and asks once to confirm the migrated marriage.
	if _, err := f.svc.Evaluate(context.Background(), f.hh.Adults[0], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	fs, _, err := f.svc.Findings(context.Background(), f.hh.Adults[1], 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	asks := 0
	for _, x := range fs {
		if x.RuleID == RuleUnitConfirm {
			asks++
			if x.Variant != "pending" || x.Visibility != scope.Household {
				t.Errorf("finding %+v", x)
			}
		}
	}
	if asks != 1 {
		t.Errorf("%d UNIT_CONFIRM findings, want 1", asks)
	}
	snap, err := f.svc.Snapshot(context.Background(), f.hh.Adults[1], 2025)
	if err != nil {
		t.Fatal(err)
	}
	if rc := NewRuleContext(snap); rc.Result.Joint == nil || !snap.TaxUnit().Couple() {
		t.Error("the couple computes without the joint variant")
	}
}

// TestUnitsFollowTheRelationship: a confirmed marriage asks nothing; corrected to cohabiting, the
// next evaluation links the year to a new de:single unit (the couple's unit stays as written) and
// the year computes without the joint variant.
func TestUnitsFollowTheRelationship(t *testing.T) {
	f := newUnitsFixture(t, 2)
	ctx := context.Background()
	a, b := f.hh.AdultPersons[0], f.hh.AdultPersons[1]
	rel := f.relate(t, a, b, partnerMarried, false)
	if _, err := f.svc.Evaluate(ctx, f.hh.Adults[0], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	couple := f.unitOf(t, f.hh.Adults[0], 2025)
	if couple.kind != UnitCouple || couple.persons != couple.rows {
		t.Fatalf("after the first evaluation: %+v", couple)
	}
	fs, _, err := f.svc.Findings(ctx, f.hh.Adults[0], 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range fs {
		if x.RuleID == RuleUnitConfirm {
			t.Errorf("a confirmed marriage asks: %+v", x)
		}
	}
	f.exec(t, f.hh.Adults[1], `UPDATE household_relationships SET kind = 'cohabiting' WHERE id = $1`, rel)
	if _, err := f.svc.Evaluate(ctx, f.hh.Adults[1], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	single := f.unitOf(t, f.hh.Adults[0], 2025)
	if single.kind != UnitSingle || single.id == couple.id || single.members[a] != UnitRoleTaxpayer || single.members[b] != UnitRoleTaxpayer {
		t.Fatalf("after the correction: %+v", single)
	}
	var kind string
	if err := f.db.InScope(ctx, f.hh.Adults[0], func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT kind FROM tax_units WHERE id = $1`, couple.id).Scan(&kind)
	}); err != nil || kind != UnitCouple {
		t.Errorf("the couple's unit changed: %q, %v", kind, err)
	}
	snap, err := f.svc.Snapshot(ctx, f.hh.Adults[0], 2025)
	if err != nil {
		t.Fatal(err)
	}
	if NewRuleContext(snap).Result.Joint != nil {
		t.Error("cohabiting adults compute a joint variant")
	}
	// Married again: the year goes back to the couple's unit, no third unit.
	f.exec(t, f.hh.Adults[1], `UPDATE household_relationships SET kind = 'married' WHERE id = $1`, rel)
	if _, err := f.svc.Evaluate(ctx, f.hh.Adults[1], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if u := f.unitOf(t, f.hh.Adults[0], 2025); u.id != couple.id {
		t.Errorf("married again: %+v, want the couple's unit %s", u, couple.id)
	}
	if n := f.unitCount(t); n != 2 {
		t.Errorf("%d units, want 2", n)
	}
}

// TestUnitsThreeMembers: a household of three keeps one unit per year with every member a taxpayer
// while the old uniqueness of tax years exists, also when two of them are married; a household of
// one is a de:single of one.
func TestUnitsThreeMembers(t *testing.T) {
	f := newUnitsFixture(t, 3, dbtest.WithMigrations(preContract(t)))
	f.relate(t, f.hh.AdultPersons[0], f.hh.AdultPersons[1], partnerMarried, false)
	if !f.oldYear(t, 2025) {
		t.Fatal("2025 not created")
	}
	f.backfill(t)
	u := f.unitOf(t, f.hh.Adults[2], 2025)
	if u.kind != UnitSingle || len(u.members) != 3 || u.persons != 3 {
		t.Fatalf("three: %+v", u)
	}
	for p, role := range u.members {
		if role != UnitRoleTaxpayer {
			t.Errorf("%s is %s", p, role)
		}
	}
	multi, err := MultiUnitEnabled(context.Background(), f.db)
	if err != nil || multi {
		t.Errorf("multi-unit = %v, %v with UNIQUE (owner_id, year) in place", multi, err)
	}

	one := newUnitsFixture(t, 1)
	if _, err := one.svc.Evaluate(context.Background(), one.hh.Adults[0], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if u := one.unitOf(t, one.hh.Adults[0], 2025); u.kind != UnitSingle || len(u.members) != 1 ||
		u.members[one.hh.AdultPersons[0]] != UnitRoleTaxpayer {
		t.Errorf("one: %+v", u)
	}
}

// TestMultiUnitAfterTheContract: the contract release (T10) dropped UNIQUE (owner_id, year) and the
// household index, so the multi-unit switch is on; a year is written with its unit, and a household
// whose logins have no persons gets no year.
func TestMultiUnitAfterTheContract(t *testing.T) {
	f := newUnitsFixture(t, 3)
	ctx := context.Background()
	if multi, err := MultiUnitEnabled(ctx, f.db); err != nil || !multi {
		t.Fatalf("multi-unit = %v, %v after the contract", multi, err)
	}
	if _, err := f.svc.Evaluate(ctx, f.hh.Adults[1], 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if u := f.unitOf(t, f.hh.Adults[2], 2025); u.kind != UnitSingle || len(u.members) != 3 || u.persons != u.rows {
		t.Errorf("three: %+v", u)
	}
	bare := f.db.SeedHousehold(t) // logins without persons
	if _, err := f.svc.UpdateYear(ctx, bare.A, 2025, YearPatch{Status: new(StatusOpen)}); !errors.Is(err, ErrNoUnit) {
		t.Errorf("a year of a household without persons = %v", err)
	}
}

// TestUnitsTablesGuarded: a unit's members and a year's unit stay inside the row's household, and a
// person joins a unit only through its derivation (the unit's creator, in the transaction that
// created it) or a plan that person approved (20270204230600_tax_unit_members_guard.sql); a stored
// unit never changes.
func TestUnitsTablesGuarded(t *testing.T) {
	f := newUnitsFixture(t, 3)
	ctx := context.Background()
	a, b, c := f.hh.Adults[0], f.hh.Adults[1], f.hh.Adults[2]
	pa, pb, pc := f.hh.AdultPersons[0], f.hh.AdultPersons[1], f.hh.AdultPersons[2]
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	u := f.unitOf(t, a, 2025)
	// A second household in the same database.
	h2 := f.db.SeedHouseholdN(t, 1, 0)
	err := f.db.InScope(ctx, h2.Adults[0], func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, tax_unit_id, person_id, role)
			VALUES ($1, $2, $3, $4, 'de:taxpayer')`, h2.Adults[0].UserID, h2.ID, u.id, h2.AdultPersons[0])
		return err
	})
	if err == nil {
		t.Error("another household joined the unit")
	}
	f.exec(t, a, `INSERT INTO tax_persons (owner_id, household_id, visibility, tax_year_id, user_id, person_id)
		SELECT $1, $2, 'household', id, $1, $3 FROM tax_years WHERE year = 2025`, a.UserID, a.HouseholdID, pa)
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_persons SET person_id = $1 WHERE user_id = $2`, pb, a.UserID)
		return err
	})
	if err == nil {
		t.Error("a tax person was linked to another member's person")
	}

	// A unit of A and B only, as the derivation writes it: the unit and its members in one transaction.
	var ab uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
			VALUES ($1, $2, 'household', 'DE', $3) RETURNING id`, a.UserID, a.HouseholdID, UnitCouple).Scan(&ab); err != nil {
			return err
		}
		for i, p := range []uuid.UUID{pa, pb} {
			role := []string{UnitRoleTaxpayer, UnitRoleSpouse}[i]
			if _, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, tax_unit_id, person_id, role)
				VALUES ($1, $2, $3, $4, $5)`, a.UserID, a.HouseholdID, ab, p, role); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("the derivation's writes: %v", err)
	}
	guarded := func(name string, s scope.Scope, q string, args ...any) {
		t.Helper()
		err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q, args...)
			return err
		})
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != "42501" {
			t.Errorf("%s = %v", name, err)
		}
	}
	addC := `INSERT INTO tax_unit_members (owner_id, household_id, tax_unit_id, person_id, role) VALUES ($1, $2, $3, $4, 'de:taxpayer')`
	// C adds themselves to A and B's unit, so as to read its shared aggregates; nor may A, later, or B.
	guarded("C joins on their own", c, addC, c.UserID, c.HouseholdID, ab, pc)
	guarded("the creator adds C later", a, addC, a.UserID, a.HouseholdID, ab, pc)
	guarded("B adds C", b, addC, b.UserID, b.HouseholdID, ab, pc)
	guarded("a member row changes", a, `UPDATE tax_unit_members SET role = 'de:spouse' WHERE tax_unit_id = $1`, ab)
	guarded("a unit changes", a, `UPDATE tax_units SET created_at = now() WHERE id = $1`, ab)
	// A hidden member: a household unit of B as the derivation of B alone would find it (its visible rows),
	// with a private row of its creator, who would then read what B shares with it.
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var hidden uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO tax_units (owner_id, household_id, visibility, jurisdiction, kind)
			VALUES ($1, $2, 'household', 'DE', $3) RETURNING id`, a.UserID, a.HouseholdID, UnitSingle).Scan(&hidden); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, tax_unit_id, person_id, role)
			VALUES ($1, $2, $3, $4, 'de:taxpayer')`, a.UserID, a.HouseholdID, hidden, pb); err != nil {
			return fmt.Errorf("the visible member: %w", err)
		}
		_, err := tx.Exec(ctx, `INSERT INTO tax_unit_members (owner_id, household_id, visibility, tax_unit_id, person_id, role)
			VALUES ($1, $2, 'private', $3, $4, 'de:taxpayer')`, a.UserID, a.HouseholdID, hidden, pa)
		return err
	})
	if pg := (*pgconn.PgError)(nil); !errors.As(err, &pg) || pg.Code != "42501" {
		t.Errorf("a private member of a household unit = %v", err)
	}

	// Through a plan: someone proposes adding C; it counts only once C and every login already in the
	// unit (A and B, whose aggregates C reads from then on) approved it, beside the quorum of the
	// household's other adults (the kind is one the quorum governs).
	plan := func(author scope.Scope, approvers ...scope.Scope) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		params := fmt.Sprintf(`{"tax_unit_id": %q, "person_id": %q}`, ab, pc)
		var others []uuid.UUID
		for _, s := range []scope.Scope{a, b, c} {
			if s.UserID != author.UserID {
				others = append(others, s.UserID)
			}
		}
		if err := f.db.InScope(ctx, author, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, params, origin, risk_class,
				approval, shared, approvers, approvals_needed, vetoes_needed, author_approved_at)
				VALUES ($1, $2, 'tax.unit_member', $3::jsonb, 'user', 'C3', 'human_in_app', true, $4, 1, 1, now()) RETURNING id`,
				author.UserID, author.HouseholdID, params, others).Scan(&id)
		}); err != nil {
			t.Fatal(err)
		}
		// The other members' copy, which their reactions refer to (the guard fills its decision columns).
		f.exec(t, author, `INSERT INTO action_shared (id, owner_id, household_id, action_kind, origin, surface, risk_class, mail_taint,
			only_shared, diff, status, created_at) VALUES ($1, $2, $3, 'tax.unit_member', 'user', 'chat', 'C3', false, true, '[]',
			'proposed', now())`, id, author.UserID, author.HouseholdID)
		for _, approver := range approvers {
			f.exec(t, approver, `INSERT INTO action_reactions (proposal_id, owner_id, household_id, kind) VALUES ($1, $2, $3, 'approval')`,
				id, approver.UserID, approver.HouseholdID)
		}
		f.exec(t, author, `UPDATE proposed_actions SET status = 'approved', decided_at = now() WHERE id = $1`, id)
		return id
	}
	addThrough := func(author scope.Scope, id uuid.UUID) error {
		return f.db.InScope(ctx, author, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT set_config('lh.tax_unit_member_plan', $1, true)`, id.String()); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, addC, author.UserID, author.HouseholdID, ab, pc)
			return err
		})
	}
	if err := addThrough(c, plan(c, b)); err == nil {
		t.Error("C added themselves with B's approval alone (the quorum), without A's")
	}
	if err := addThrough(a, plan(a, b)); err == nil {
		t.Error("C added through a plan C did not approve")
	}
	if err := addThrough(a, plan(a, c)); err == nil {
		t.Error("C added through a plan B, a member of the unit, did not approve")
	}
	if err := addThrough(a, plan(a, b, c)); err != nil {
		t.Errorf("C added through the plan C and the unit's members approved: %v", err)
	}
}
