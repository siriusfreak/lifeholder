package dbtest

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type member struct {
	name, role, locale string
}

func members(t *testing.T, d *DB, s scope.Scope) []member {
	t.Helper()
	ctx := context.Background()
	var out []member
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT display_name, role, locale FROM users ORDER BY display_name`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (member, error) {
			var m member
			return m, r.Scan(&m.name, &m.role, &m.locale)
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSeedHouseholdN(t *testing.T) {
	d := New(t)
	one := d.SeedHouseholdN(t, 1, 0)
	if got := members(t, d, one.Owner()); !slices.Equal(got, []member{{"A", "owner", "en"}}) {
		t.Errorf("one-member household: %v", got)
	}
	if len(one.Others(one.Owner())) != 0 || len(one.AdultPersons) != 1 || one.Children != nil {
		t.Errorf("one-member household: others %v, persons %v, children %v", one.Others(one.Owner()), one.AdultPersons, one.Children)
	}

	three := d.SeedHouseholdN(t, 3, 0)
	want := []member{{"A", "owner", "en"}, {"B", "member", "en"}, {"C", "member", "en"}}
	for _, s := range three.Adults {
		if s.HouseholdID != three.ID {
			t.Fatalf("scope %v outside household %s", s, three.ID)
		}
		if got := members(t, d, s); !slices.Equal(got, want) {
			t.Errorf("as %s: members %v, want %v", s.UserID, got, want)
		}
	}
	if others := three.Others(three.Adults[1]); len(others) != 2 || others[0] != three.Adults[0] || others[1] != three.Adults[2] {
		t.Errorf("others of B = %v", others)
	}
	// Households stay apart, and the two-member seed is unchanged.
	if got := members(t, d, d.SeedHousehold(t).A); !slices.Equal(got, []member{{"A", "owner", "ru"}, {"B", "member", "ru"}}) {
		t.Errorf("SeedHousehold: %v", got)
	}

	for _, n := range [][2]int{{0, 0}, {MaxSeedPersons + 1, 0}, {1, -1}, {1, MaxSeedPersons + 1}} {
		if msg := fatalOf(t, func(tb testing.TB) { d.SeedHouseholdN(tb, n[0], n[1]) }); msg == "" {
			t.Errorf("SeedHouseholdN(%d, %d) did not fail", n[0], n[1])
		}
	}
}

// With household_persons (ADR 0008 §1, migration 20270204110000), every adult gets a person bound
// to the login and every child one without, all visible to the household.
func TestSeedHouseholdNWritesPersons(t *testing.T) {
	d := New(t)
	ctx := context.Background()
	h := d.SeedHouseholdN(t, 2, 2)
	if len(h.AdultPersons) != 2 || len(h.Children) != 2 {
		t.Fatalf("persons %v, children %v", h.AdultPersons, h.Children)
	}
	var got []string
	if err := d.InScope(ctx, h.Adults[1], func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT p.kind, p.display_name, p.user_id IS NOT DISTINCT FROM p.owner_id, p.id
			FROM household_persons p ORDER BY p.kind, p.display_name`)
		if err != nil {
			return err
		}
		got, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (string, error) {
			var kind, name string
			var self bool
			var id uuid.UUID
			err := r.Scan(&kind, &name, &self, &id)
			return fmt.Sprintf("%s %s self=%v known=%v", kind, name, self, slices.Contains(append(slices.Clone(h.AdultPersons), h.Children...), id)), err
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"adult A self=true known=true", "adult B self=true known=true", "child Child 1 self=false known=true", "child Child 2 self=false known=true"}
	if !slices.Equal(got, want) {
		t.Errorf("persons seen by B = %q, want %q", got, want)
	}
}

// fatalOf runs fn with a testing.TB whose Fatal stops fn and returns the message ("" when fn
// returned normally).
func fatalOf(t *testing.T, fn func(testing.TB)) string {
	t.Helper()
	r := &fatalRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(r)
	}()
	<-done
	return r.msg
}

type fatalRecorder struct {
	testing.TB
	msg string
}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func (r *fatalRecorder) Helper() {}
