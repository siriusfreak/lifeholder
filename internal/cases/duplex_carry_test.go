package cases

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A duplex merge (documents §9.69) carries the owner's hand-made case items of a scan to the
// merged document and its undo brings them back with their visibility; suggestions and the
// spouse's items stay.
func TestCarrySubject(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	a := hh.A
	from, to := uuid.New(), uuid.New()
	var manual, suggested uuid.UUID
	var carried map[uuid.UUID]scope.Visibility
	err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		var c uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO cases (owner_id, household_id, visibility, title) VALUES ($1, $2, 'household', 'x')
			RETURNING id`, a.UserID, a.HouseholdID).Scan(&c); err != nil {
			return err
		}
		for _, x := range []struct {
			dst    *uuid.UUID
			origin string
			subj   uuid.UUID
		}{{&manual, "manual", from}, {&suggested, "suggestion", uuid.New()}} {
			if err := tx.QueryRow(ctx, `INSERT INTO case_items (owner_id, household_id, visibility, case_id, subject_kind, subject_id, origin)
				VALUES ($1, $2, 'household', $3, 'document', $4, $5) RETURNING id`, a.UserID, a.HouseholdID, c, x.subj, x.origin).Scan(x.dst); err != nil {
				return err
			}
		}
		var err error
		carried, err = DocumentDerived{}.CarrySubject(ctx, tx, ItemDocument, from, to, scope.Private)
		return err
	})
	if err != nil || len(carried) != 1 || carried[manual] != scope.Household {
		t.Fatalf("carried %v: %v", carried, err)
	}
	read := func() (uuid.UUID, string) {
		var s uuid.UUID
		var v string
		_ = d.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT subject_id, visibility FROM case_items WHERE id = $1`, manual).Scan(&s, &v)
		})
		return s, v
	}
	if s, v := read(); s != to || v != "private" {
		t.Fatalf("after carry: %s %s", s, v)
	}
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.ReturnSubject(ctx, tx, ItemDocument, carried, from, scope.Household)
	}); err != nil {
		t.Fatal(err)
	}
	// The household item made private by the merge is household again after the undo.
	if s, v := read(); s != from || v != "household" {
		t.Fatalf("after return: %s %s", s, v)
	}
	// Back to a private source: the item is private, whatever it was before.
	if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.ReturnSubject(ctx, tx, ItemDocument, carried, from, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	if _, v := read(); v != "private" {
		t.Fatalf("returned to a private source: %s", v)
	}
}
