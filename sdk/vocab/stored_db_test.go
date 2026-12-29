package vocab

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

func TestStoredAndOrphans(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	s := Set{Name: "vocab_probe.carrier", Shape: ShapeName, Columns: []Column{{Table: "vocab_probe", Column: "carrier"},
		{Table: "vocab_probe", Column: "sources", Array: true}}}
	r, err := New(nil, Declared{Unit: "probe", Sets: []Set{s}, Entries: Values(s.Name, "dhl", "drive")})
	if err != nil {
		t.Fatal(err)
	}
	err = d.Unscoped(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `CREATE TEMP TABLE vocab_probe (carrier text, sources text[]) ON COMMIT DROP`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vocab_probe VALUES ('dhl', '{drive}'), ('dhl', '{drive,drive,nextcloud}'),
			('postnl', NULL), (NULL, '{nextcloud}')`); err != nil {
			return err
		}
		got, err := Stored(ctx, tx, s)
		if err != nil {
			return err
		}
		carriers, sources := got[Column{Table: "vocab_probe", Column: "carrier"}], got[Column{Table: "vocab_probe", Column: "sources", Array: true}]
		if len(carriers) != 2 || carriers["dhl"] != 2 || carriers["postnl"] != 1 {
			t.Errorf("carriers = %v", carriers)
		}
		if len(sources) != 2 || sources["drive"] != 2 || sources["nextcloud"] != 2 {
			t.Errorf("sources = %v", sources)
		}
		orphans, err := r.Orphans(ctx, tx)
		if err != nil {
			return err
		}
		want := []Orphan{
			{Set: s.Name, Column: Column{Table: "vocab_probe", Column: "carrier"}, Key: "postnl", Rows: 1},
			{Set: s.Name, Column: Column{Table: "vocab_probe", Column: "sources", Array: true}, Key: "nextcloud", Rows: 2},
		}
		if len(orphans) != len(want) {
			t.Fatalf("orphans = %+v", orphans)
		}
		for i := range want {
			if orphans[i] != want[i] {
				t.Errorf("orphan %d = %+v, want %+v", i, orphans[i], want[i])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
