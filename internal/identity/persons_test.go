package identity

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// logins is a household as a release before persons left it: n users (the first the owner), no
// household_persons rows, and taxYear tax years of the owner. names are the users' display names ("" =
// none yet, as a seeded member before the first login).
func logins(t *testing.T, d *dbtest.DB, taxYears int, names ...string) []scope.Scope {
	t.Helper()
	ctx := context.Background()
	hh := uuid.New()
	out := make([]scope.Scope, len(names))
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO households (id, name) VALUES ($1, 'before persons')`, hh); err != nil {
			return err
		}
		for i, n := range names {
			id := uuid.New()
			role := "member"
			if i == 0 {
				role = "owner"
			}
			// created_at in member order, so the order does not hang on the clock's resolution.
			if _, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name, role, created_at)
				VALUES ($1, $2, $3, $4, $5, now() - make_interval(mins => $6))`,
				id, hh, fmt.Sprintf("member%d.%s@example.test", i+1, id.String()[:4]), n, role, 100-i); err != nil {
				return err
			}
			out[i] = scope.Scope{UserID: id, HouseholdID: hh}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for y := range taxYears {
		addTaxYear(t, d, out[0], 2024+y)
	}
	return out
}

func addTaxYear(t *testing.T, d *dbtest.DB, s scope.Scope, year int) {
	t.Helper()
	ctx := context.Background()
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_years (owner_id, household_id, visibility, year) VALUES ($1, $2, 'household', $3)`,
			s.UserID, s.HouseholdID, year)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func peopleOf(t *testing.T, svc *Service, s scope.Scope) port.People {
	t.Helper()
	p, err := svc.People(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func personsService(t *testing.T, d *dbtest.DB, log *bytes.Buffer) *Service {
	t.Helper()
	catalog, err := events.NewCatalog((&Module{}).EventKinds()...)
	if err != nil {
		t.Fatal(err)
	}
	logger := discard
	if log != nil {
		logger = slog.New(slog.NewTextHandler(log, nil))
	}
	c := clock.NewFake(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	return NewService(d, Config{Members: []string{owner}}, c, logger, WithPublisher(events.NewOutbox(catalog, nopInserter{}, c)))
}

// The start's backfill (ADR 0008 §1) for households of one, two and three logins: an adult person per
// login, and the migrated marriage only for exactly two logins with a tax year.
func TestFillPersonsByHouseholdSize(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // households as releases before the contract left them
	ctx := context.Background()
	one := logins(t, d, 1, "Anna")
	two := logins(t, d, 2, "Anna", "")
	twoNoTax := logins(t, d, 0, "Anna", "Boris")
	three := logins(t, d, 1, "Anna", "Boris", "Clara")
	var log bytes.Buffer
	svc := personsService(t, d, &log)
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name    string
		members []scope.Scope
		married bool
	}{{"one", one, false}, {"two", two, true}, {"two without tax years", twoNoTax, false}, {"three", three, false}} {
		for _, as := range c.members {
			p := peopleOf(t, svc, as)
			if len(p.Persons) != len(c.members) || p.Adults() != len(c.members) || p.Children() != 0 {
				t.Fatalf("%s: persons %+v", c.name, p.Persons)
			}
			for i, m := range c.members {
				if p.Persons[i].UserID != m.UserID || p.Persons[i].Kind != port.PersonAdult {
					t.Errorf("%s: person %d = %+v, want the login of member %d", c.name, i, p.Persons[i], i+1)
				}
			}
			if !c.married {
				if len(p.Relationships) != 0 {
					t.Errorf("%s: relationships %+v", c.name, p.Relationships)
				}
				continue
			}
			if len(p.Relationships) != 1 {
				t.Fatalf("%s: relationships %+v", c.name, p.Relationships)
			}
			r := p.Relationships[0]
			if r.Kind != port.RelationshipMarried || r.Source != port.SourceMigrated || !r.NeedsConfirmation() ||
				r.PersonA != p.Persons[0].ID || r.PersonB != p.Persons[1].ID || r.ValidFrom != nil || r.ValidTo != nil {
				t.Errorf("%s: relationship %+v", c.name, r)
			}
			partner, _, ok := p.Partner(p.Persons[0].ID, time.Now())
			if !ok || partner.ID != p.Persons[1].ID {
				t.Errorf("%s: partner of the first = %+v %v", c.name, partner, ok)
			}
		}
	}
	// A login without a display name gets the part of its address before the @ (the member's name
	// once they have one, as GetMe shows it).
	if p := peopleOf(t, svc, two[0]); p.Persons[1].DisplayName != "member2."+two[1].UserID.String()[:4] {
		t.Errorf("nameless login: %q", p.Persons[1].DisplayName)
	}
	if got := strings.Count(log.String(), "identity: household persons filled"); got != 4 {
		t.Errorf("fill logged %d households:\n%s", got, log.String())
	}
	if !strings.Contains(log.String(), "persons=2 relationship=married") {
		t.Errorf("the married household's line:\n%s", log.String())
	}

	// The next start writes nothing and logs nothing.
	log.Reset()
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	if log.Len() != 0 {
		t.Errorf("second fill logged:\n%s", log.String())
	}
	if p := peopleOf(t, svc, two[1]); len(p.Persons) != 2 || len(p.Relationships) != 1 {
		t.Errorf("second fill changed the couple: %+v", p)
	}
}

// Users a previous release creates after a rollback get their person at the next start; a household
// that has persons already is never assumed married, whoever joins it.
func TestFillPersonsAfterRollbackAndLaterMembers(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // households as releases before the contract left them
	ctx := context.Background()
	couple := logins(t, d, 1, "Anna", "Boris")
	single := logins(t, d, 1, "Clara")
	svc := personsService(t, d, nil)
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	join := func(hh uuid.UUID, name string) scope.Scope {
		t.Helper()
		id := uuid.New()
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name, role) VALUES ($1, $2, $3, $4, 'member')`,
				id, hh, id.String()+"@example.test", name)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return scope.Scope{UserID: id, HouseholdID: hh}
	}
	// The previous release adds a third member to the couple and a second one to the single
	// household, both after this release filled them.
	third := join(couple[0].HouseholdID, "Dora")
	second := join(single[0].HouseholdID, "Emil")
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	p := peopleOf(t, svc, third)
	if len(p.Persons) != 3 || p.Persons[2].UserID != third.UserID || len(p.Relationships) != 1 {
		t.Errorf("couple with a third member: %+v", p)
	}
	p = peopleOf(t, svc, second)
	if len(p.Persons) != 2 || len(p.Relationships) != 0 {
		t.Errorf("a member who joined later is assumed a spouse: %+v", p)
	}
}

// GetMe lists the persons with their relationships; either member confirms the migrated marriage once,
// optionally correcting it; a relationship of another household is unknown.
func TestConfirmRelationship(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // households as releases before the contract left them
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	addTaxYear(t, d, hh.A, 2025)
	stranger := logins(t, d, 1, "Xavier", "Yvonne")
	svc := personsService(t, d, nil)
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	me, err := svc.Me(ctx, hh.B)
	if err != nil {
		t.Fatal(err)
	}
	if len(me.Household.Persons) != 2 || len(me.Household.Relationships) != 1 || !me.Household.Relationships[0].NeedsConfirmation() {
		t.Fatalf("me: %+v %+v", me.Household.Persons, me.Household.Relationships)
	}
	rel := me.Household.Relationships[0].ID
	strangers := peopleOf(t, svc, stranger[0])

	var verr *ValidationError
	married := port.RelationshipMarried
	parent := port.RelationshipParentOf
	for _, bad := range []struct {
		name  string
		c     []RelationshipConfirmation
		field string
	}{
		{"unknown", []RelationshipConfirmation{{ID: uuid.New()}}, "confirm_relationships[0].id"},
		{"another household's", []RelationshipConfirmation{{ID: strangers.Relationships[0].ID}}, "confirm_relationships[0].id"},
		{"no id", []RelationshipConfirmation{{}}, "confirm_relationships[0].id"},
		{"twice", []RelationshipConfirmation{{ID: rel}, {ID: rel}}, "confirm_relationships[1].id"},
		{"parent_of", []RelationshipConfirmation{{ID: rel, Kind: &parent}}, "confirm_relationships[0].kind"},
	} {
		_, err := svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{ConfirmRelationships: bad.c})
		if !errors.As(err, &verr) || verr.Fields[0].Field != bad.field {
			t.Errorf("%s: %v", bad.name, err)
		}
	}

	// Boris (not the row's owner: the fill wrote it in Anna's scope) confirms it as married.
	me, err = svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{{ID: rel, Kind: &married}}})
	if err != nil {
		t.Fatal(err)
	}
	r := me.Household.Relationships[0]
	if r.NeedsConfirmation() || r.ConfirmedBy != hh.B.UserID || r.ConfirmedAt == nil || r.Kind != married {
		t.Fatalf("after confirming: %+v", r)
	}
	if got := householdEvents(t, d, hh.A); len(got) != 1 || got[0][port.PayloadPersons] != port.SettingsChanged {
		t.Errorf("events: %v", got)
	}
	// The same answer again changes nothing and publishes nothing.
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{{ID: rel}}}); err != nil {
		t.Fatal(err)
	}
	if got := householdEvents(t, d, hh.A); len(got) != 1 {
		t.Errorf("a repeated confirmation published: %v", got)
	}
	// Anna corrects it: once confirmed, the marriage binds Boris, so a correction is a plan he approves
	// (owner decision 21, SaveRelationship in invites_people_test.go); the confirmation path refuses it.
	partner := port.RelationshipRegisteredPartner
	since := date(2019, time.June, 1)
	_, err = svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{{ID: rel, Kind: &partner, ValidFrom: &since}}})
	if !isField(err, "confirm_relationships[0].id") {
		t.Fatalf("a correction of the confirmed marriage alone: %v", err)
	}
	me, err = svc.Me(ctx, hh.A)
	if err != nil {
		t.Fatal(err)
	}
	if r = me.Household.Relationships[0]; r.Kind != married || r.ConfirmedBy != hh.B.UserID || r.Source != port.SourceMigrated {
		t.Fatalf("after the refused correction: %+v", r)
	}
	if !r.Partnership() || !r.ValidOn(since) {
		t.Errorf("partnership dates: %+v", r)
	}
}

// The tables keep a person's login and a relationship's persons inside the household, whatever a member
// writes directly.
func TestPersonsStayInTheirHousehold(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHouseholdN(t, 2, 1)
	other := d.SeedHouseholdN(t, 1, 0)
	write := func(s scope.Scope, sql string, args ...any) error {
		return d.InScope(ctx, s, func(tx pgx.Tx) error { _, err := tx.Exec(ctx, sql, args...); return err })
	}
	var pg *pgconn.PgError
	// A person bound to a login of another household.
	err := write(hh.Owner(), `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
		VALUES ($1, $2, $3, 'adult', 'x')`, hh.Owner().UserID, hh.ID, other.Owner().UserID)
	if !errors.As(err, &pg) || pg.Code != "23503" {
		t.Errorf("foreign login: %v", err)
	}
	// A child with a login.
	err = write(hh.Owner(), `UPDATE household_persons SET kind = 'child' WHERE id = $1`, hh.AdultPersons[1])
	if !errors.As(err, &pg) || pg.Code != "23514" {
		t.Errorf("a login made a child: %v", err)
	}
	// A relationship with a person of another household.
	err = write(hh.Owner(), `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind)
		VALUES ($1, $2, $3, $4, 'married')`, hh.Owner().UserID, hh.ID, hh.AdultPersons[0], other.AdultPersons[0])
	if !errors.As(err, &pg) || pg.Code != "23503" {
		t.Errorf("relationship across households: %v", err)
	}
	// Within the household it works, and the second member may update the owner's row.
	if err := write(hh.Owner(), `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind)
		VALUES ($1, $2, $3, $4, 'parent_of')`, hh.Owner().UserID, hh.ID, hh.AdultPersons[0], hh.Children[0]); err != nil {
		t.Fatal(err)
	}
	if err := write(hh.Adults[1], `UPDATE household_persons SET birth_date = '2020-05-01' WHERE id = $1`, hh.Children[0]); err != nil {
		t.Fatal(err)
	}
	svc := personsService(t, d, nil)
	p := peopleOf(t, svc, hh.Adults[1])
	if p.Adults() != 2 || p.Children() != 1 || len(p.Relationships) != 1 || p.Relationships[0].Kind != port.RelationshipParentOf {
		t.Fatalf("people: %+v", p)
	}
	if c, ok := p.Person(hh.Children[0]); !ok || c.BirthDate == nil || !c.BirthDate.Equal(date(2020, time.May, 1)) || c.UserID != uuid.Nil {
		t.Errorf("child: %+v", c)
	}
	// The other household sees none of it.
	if p := peopleOf(t, svc, other.Owner()); len(p.Persons) != 1 || len(p.Relationships) != 0 {
		t.Errorf("stranger sees %+v", p)
	}
	// SeedHouseholdN's persons are complete: the fill has nothing to do.
	var log bytes.Buffer
	if err := personsService(t, d, &log).FillPersons(ctx); err != nil || log.Len() != 0 {
		t.Errorf("fill over seeded persons: %v\n%s", err, log.String())
	}
}

// TestPersonsUpgrade is the upgrade of a deployed database: every migration but the persons one, the
// couple with a tax year as the previous release has them, then the migration (no data in SQL), the
// start's fill in a member's scope, and the Down section.
func TestPersonsUpgrade(t *testing.T) {
	e := dbtest.NewUnmigrated(t)
	ctx := context.Background()
	const file = "20270204110000_identity_household_persons.sql"
	before := fstest.MapFS{}
	err := fs.WalkDir(migrations.FS, ".", func(p string, de fs.DirEntry, err error) error {
		// The persons migration and every later one (they may build on it) come after the deployed data.
		if err != nil || de.IsDir() || (strings.HasSuffix(p, ".sql") && p >= file) {
			return err
		}
		b, err := fs.ReadFile(migrations.FS, p)
		before[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(migrations.FS, file); err != nil {
		t.Fatalf("migration file set is wrong: %v", err)
	}
	if err := db.Migrate(ctx, e.OwnerDSN, before, discard); err != nil {
		t.Fatal(err)
	}
	super, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	super.Path = "/" + e.Name
	conn, err := pgx.Connect(ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	hid, ownerID, memberID := uuid.New(), uuid.New(), uuid.New()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO households (id, name) VALUES ($1, 'deployed')`, []any{hid}},
		{`INSERT INTO users (id, household_id, email, display_name, role, created_at) VALUES ($1, $2, 'owner@example.test', 'Owner', 'owner', now() - interval '1 day')`, []any{ownerID, hid}},
		{`INSERT INTO users (id, household_id, email, display_name, role) VALUES ($1, $2, 'member@example.test', 'Member', 'member')`, []any{memberID, hid}},
		{`INSERT INTO tax_years (owner_id, household_id, year) VALUES ($1, $2, 2025)`, []any{ownerID, hid}},
	} {
		if _, err := conn.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Migrate(ctx, e.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT (SELECT count(*) FROM household_persons) + (SELECT count(*) FROM household_relationships)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows after the migration: %d %v", n, err)
	}
	app, err := pgx.Connect(ctx, e.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)
	// The system role's grant is the dbtest suites' (their AsSystem is that role); here the
	// enumeration runs as the superuser, the writes as the app role under RLS.
	svc := NewService(upgradeDB{app: app, super: conn}, Config{Members: []string{"owner@example.test"}}, clock.System{}, discard)
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := svc.People(ctx, scope.Scope{UserID: memberID, HouseholdID: hid})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Persons) != 2 || p.Persons[0].UserID != ownerID || p.Persons[0].DisplayName != "Owner" || p.Persons[1].UserID != memberID ||
		len(p.Pending()) != 1 || p.Pending()[0].PersonA != p.Persons[0].ID {
		t.Fatalf("after the fill: %+v", p)
	}
	// The Down section removes the tables and their functions again, after the later migrations' Down
	// sections in reverse order (a later one may reference the tables: the tax units, T8).
	later, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(later)
	for _, f := range slices.Backward(later) {
		if isContract(f) {
			continue // not applied: preContract
		}
		if f <= file {
			break
		}
		if _, err := conn.Exec(ctx, migrationSection(t, f, "-- +goose Down")); err != nil {
			t.Fatalf("down %s: %v", f, err)
		}
	}
	if _, err := conn.Exec(ctx, migrationSection(t, file, "-- +goose Down")); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname IN ('household_persons', 'household_relationships')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("tables after down: %d %v", n, err)
	}
}

// TestPersonsIsolation is the §9.1 contract for household_persons (a person without a login, private
// or shared) and household_relationships (always shared): another household and an unscoped
// connection see none of them, a member sees another's shared rows only.
func TestPersonsIsolation(t *testing.T) {
	d := dbtest.New(t)
	exists := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM `+table+` WHERE id = $1)`, id).Scan(&ok)
			return ok, err
		}
	}
	person := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO household_persons (owner_id, household_id, visibility, kind, display_name)
			VALUES ($1, $2, $3, 'child', 'Kind') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	t.Run("household_persons", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, person, exists("household_persons"))
	})
	t.Run("household_relationships", func(t *testing.T) {
		ctx := context.Background()
		hh := d.SeedHousehold(t)
		stranger := d.SeedHousehold(t).A
		var id uuid.UUID
		err := d.InScope(ctx, hh.A, func(tx pgx.Tx) error {
			a, err := person(ctx, tx, hh.A, scope.Household)
			if err != nil {
				return err
			}
			b, err := person(ctx, tx, hh.A, scope.Household)
			if err != nil {
				return err
			}
			return tx.QueryRow(ctx, `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind)
				VALUES ($1, $2, $3, $4, 'cohabiting') RETURNING id`, hh.A.UserID, hh.A.HouseholdID, a, b).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		seen := func(s *scope.Scope) bool {
			t.Helper()
			var ok bool
			fn := func(tx pgx.Tx) error {
				var err error
				ok, err = exists("household_relationships")(ctx, tx, id)
				return err
			}
			if s == nil {
				err = d.Unscoped(ctx, fn)
			} else {
				err = d.InScope(ctx, *s, fn)
			}
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		if !seen(&hh.A) || !seen(&hh.B) || seen(&stranger) || seen(nil) {
			t.Errorf("relationship seen by A %v, B %v, a stranger %v, no scope %v", seen(&hh.A), seen(&hh.B), seen(&stranger), seen(nil))
		}
		// A stranger's update reaches nothing; a private relationship cannot be stored.
		err = d.InScope(ctx, stranger, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE household_relationships SET kind = 'married' WHERE id = $1`, id)
			if err == nil && tag.RowsAffected() != 0 {
				t.Error("a stranger updated the relationship")
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		err = d.InScope(ctx, hh.A, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE household_relationships SET visibility = 'private' WHERE id = $1`, id)
			return err
		})
		if err == nil {
			t.Error("a relationship was made private")
		}
	})
}
