package syshealth

import (
	"context"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// Stored values no unit registers are reported, in the caller's view only: a member's private rows
// are theirs, the household's rows both members'. Without a registry the check does not run.
func TestVocabularyOrphans(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	for _, row := range []struct {
		owner  string
		vis    string
		number string
		carr   string
	}{{"a", "private", "ABC1234567", "dhl"}, {"a", "private", "ABC1234568", "postnl"}, {"a", "household", "ABC1234569", "bpost"},
		{"b", "private", "ABC1234570", "postnl"}} {
		sc := a
		if row.owner == "b" {
			sc = b
		}
		f.db.MustExec(t, sc, `INSERT INTO shipments (owner_id, household_id, visibility, carrier, tracking_number, source)
			VALUES ($1, $2, $3, $4, $5, 'manual')`, sc.UserID, sc.HouseholdID, row.vis, row.carr, row.number)
	}
	if orphans, checked, err := f.svc.VocabularyOrphans(ctx, a); err != nil || checked || orphans != nil {
		t.Fatalf("without a registry: %v %v %v", orphans, checked, err)
	}
	reg, err := vocab.New(nil, vocab.Declared{Unit: "shipments", Sets: []vocab.Set{{Name: "shipments.carrier", Shape: vocab.ShapeName,
		Columns: []vocab.Column{{Table: "shipments", Column: "carrier"}}}}, Entries: vocab.Values("shipments.carrier", "dhl")})
	if err != nil {
		t.Fatal(err)
	}
	(&Module{svc: f.svc}).UseVocabulary(reg)
	(&Module{svc: f.svc}).UseVocabulary(nil) // ignored

	got, checked, err := f.svc.VocabularyOrphans(ctx, a)
	if err != nil || !checked {
		t.Fatal(checked, err)
	}
	want := map[string]int64{"bpost": 1, "postnl": 1}
	if len(got) != len(want) {
		t.Fatalf("A's orphans = %+v", got)
	}
	for _, o := range got {
		if o.Set != "shipments.carrier" || o.Column.String() != "shipments.carrier" || want[o.Key] != o.Rows {
			t.Errorf("orphan %+v", o)
		}
	}
	gotB, _, err := f.svc.VocabularyOrphans(ctx, b)
	if err != nil || len(gotB) != 2 || gotB[0].Key != "bpost" || gotB[1].Key != "postnl" || gotB[1].Rows != 1 {
		t.Fatalf("B's orphans = %+v %v", gotB, err)
	}

	st, err := f.svc.Status(ctx, a, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.VocabularyOrphans) != 2 || st.VocabularyOrphans[0].Key != "bpost" || st.OrphansNote == "" {
		t.Fatalf("system_status: %+v %q", st.VocabularyOrphans, st.OrphansNote)
	}
	if st, err := f.svc.Status(ctx, a, "shipments.track", true); err != nil || st.VocabularyOrphans != nil {
		t.Fatalf("a kind's status carries no orphans: %+v %v", st.VocabularyOrphans, err)
	}
}
