package catalog

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// merchant is an entry of a kind people customise.
type merchant struct {
	Entry    `yaml:",inline"`
	Names    []string          `yaml:"names"`
	Category string            `yaml:"category,omitempty"`
	Attrs    map[string]string `yaml:"attrs,omitempty"`
}

type merchants = File[merchant, *merchant]

var merchantsKind = Kind[merchants, *merchants]{ID: "merchants", Schema: 1, Overridable: true}

func keys(ms []merchant) string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Key+"="+m.Category)
	}
	return strings.Join(out, ",")
}

func TestApply(t *testing.T) {
	base := []merchant{
		{Entry: Entry{Key: "rewe"}, Names: []string{"REWE"}, Category: "groceries", Attrs: map[string]string{"chain": "yes", "app": "x"}},
		{Entry: Entry{Key: "dm"}, Names: []string{"dm"}, Category: "drugstore"},
		{Entry: Entry{Key: "bahn"}, Names: []string{"DB"}, Category: "travel"},
	}
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ov := func(vis scope.Visibility, key string, op Op, v map[string]any, after time.Duration) Override {
		return Override{ID: uuid.New(), Visibility: vis, Catalog: "merchants", EntryKey: key, Op: op, Value: v, UpdatedAt: t0.Add(after)}
	}
	got, skipped := Apply(base, []Override{
		// The member's private patch wins over the household's, whatever the order of the changes.
		ov(scope.Private, "rewe", OpPatch, map[string]any{"category": "mine"}, 0),
		ov(scope.Household, "rewe", OpPatch, map[string]any{"category": "shared", "attrs": map[string]any{"app": nil, "card": "y"}}, time.Hour),
		ov(scope.Household, "dm", OpHide, nil, 0),
		ov(scope.Household, "lidl", OpAdd, map[string]any{"names": []any{"Lidl"}, "category": "groceries"}, 0),
		ov(scope.Household, "bahn", OpAdd, map[string]any{"names": []any{"Deutsche Bahn"}, "category": "rail"}, 0),
		ov(scope.Household, "gone", OpPatch, map[string]any{"category": "x"}, 0), // no such entry: nothing
		ov(scope.Household, "gone", OpHide, nil, 0),
		// Broken overrides change nothing and come back with the reason.
		ov(scope.Household, "bad1", OpAdd, map[string]any{"colour": "red"}, 0),
		ov(scope.Household, "bad2", OpAdd, map[string]any{"key": "other"}, 0),
		ov(scope.Household, "rewe", OpPatch, map[string]any{"key": "x"}, 2*time.Hour),
		ov(scope.Household, "rewe", "rename", nil, 0),
		ov(scope.Household, "Bad Key", OpHide, nil, 0),
		ov(scope.Household, "bad3", OpAdd, map[string]any{"valid_from": "soon"}, 0),
	})
	if want := "rewe=mine,bahn=rail,lidl=groceries"; keys(got) != want {
		t.Errorf("Apply = %s, want %s", keys(got), want)
	}
	if a := got[0].Attrs; a["chain"] != "yes" || a["card"] != "y" || a["app"] != "" || len(a) != 2 {
		t.Errorf("merge patch of attrs: %v", a)
	}
	if got[1].Names[0] != "Deutsche Bahn" || got[2].Names[0] != "Lidl" {
		t.Errorf("added entries %+v", got)
	}
	if len(skipped) != 6 {
		t.Errorf("skipped %d: %+v", len(skipped), skipped)
	}
	if keys(base) != "rewe=groceries,dm=drugstore,bahn=travel" || base[0].Attrs["app"] != "x" {
		t.Error("Apply changed its input")
	}
}

// A patch of a key with several dated entries that fits one of them and not another is skipped
// as a whole: no entry of the key changes.
func TestApplyPatchIsAllOrNothing(t *testing.T) {
	base := []merchant{
		{Entry: Entry{Key: "tariff", ValidFrom: "2020-01-01", ValidTo: "2022-12-31"}, Category: "old"},
		{Entry: Entry{Key: "tariff", ValidFrom: "2023-01-01"}, Category: "new"},
	}
	got, skipped := Apply(base, []Override{{ID: uuid.New(), Visibility: scope.Household, Catalog: "merchants",
		EntryKey: "tariff", Op: OpPatch, Value: map[string]any{"valid_to": "2021-06-30", "category": "patched"}}})
	if len(skipped) != 1 {
		t.Fatalf("skipped %+v", skipped)
	}
	if got[0].ValidTo != "2022-12-31" || got[0].Category != "old" || got[1].Category != "new" {
		t.Errorf("a skipped patch changed the catalogue: %+v", got)
	}
}

// TestStore: a member writes only their own overrides, sees the household's and their own private
// ones, never another member's private ones, and a legal table takes none.
func TestStore(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	reg := NewRegistry()
	reg.Declare(merchantsKind)
	reg.Declare(legalKind)
	s := Store{Kinds: reg}
	ctx := context.Background()
	put := func(sc scope.Scope, o Override) (Override, error) {
		var out Override
		err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			out, err = s.Put(ctx, tx, sc, o)
			return err
		})
		return out, err
	}
	list := func(sc scope.Scope) []Override {
		var out []Override
		if err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			out, err = s.List(ctx, tx, "merchants")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	first, err := put(hh.A, Override{Visibility: scope.Household, Catalog: "merchants", EntryKey: "rewe", Op: OpPatch,
		Value: map[string]any{"category": "shared"}})
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == uuid.Nil || first.OwnerID != hh.A.UserID {
		t.Errorf("Put = %+v", first)
	}
	if _, err := put(hh.A, Override{Visibility: scope.Private, Catalog: "merchants", EntryKey: "dm", Op: OpHide,
		Value: map[string]any{"ignored": true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := put(hh.B, Override{Visibility: scope.Private, Catalog: "merchants", EntryKey: "rewe", Op: OpPatch,
		Value: map[string]any{"category": "mine"}}); err != nil {
		t.Fatal(err)
	}
	// The same key again replaces the member's own override.
	again, err := put(hh.A, Override{Visibility: scope.Household, Catalog: "merchants", EntryKey: "rewe", Op: OpPatch,
		Value: map[string]any{"category": "shared2", "attrs": map[string]any{"n": 1}}})
	if err != nil || again.ID != first.ID {
		t.Fatalf("Put again = %+v, %v", again, err)
	}
	a, b := list(hh.A), list(hh.B)
	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("A sees %d, B sees %d", len(a), len(b))
	}
	for _, o := range b {
		if o.EntryKey == "dm" {
			t.Error("B sees A's private override")
		}
		if o.EntryKey == "rewe" && o.OwnerID == hh.A.UserID {
			if o.Value["category"] != "shared2" || o.Value["attrs"].(map[string]any)["n"] != float64(1) {
				t.Errorf("value %v", o.Value)
			}
		}
	}
	for _, o := range a {
		if o.EntryKey == "dm" && (o.Op != OpHide || len(o.Value) != 0) {
			t.Errorf("hide keeps no value: %+v", o)
		}
	}
	if len(list(other.A)) != 0 {
		t.Error("another household sees the overrides")
	}
	got, skipped := Apply([]merchant{{Entry: Entry{Key: "rewe"}, Category: "groceries"}, {Entry: Entry{Key: "dm"}}}, b)
	if keys(got) != "rewe=mine,dm=" || len(skipped) != 0 {
		t.Errorf("B's catalogue %s, skipped %v", keys(got), skipped)
	}
	// B cannot delete A's override; A can.
	del := func(sc scope.Scope, key string) bool {
		var ok bool
		if err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			ok, err = s.Delete(ctx, tx, "merchants", key)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if del(hh.B, "dm") || !del(hh.A, "dm") || del(hh.A, "dm") {
		t.Error("Delete")
	}
	for name, o := range map[string]Override{
		"legal table": {Visibility: scope.Household, Catalog: "legal.rent", EntryKey: "a", Op: OpHide},
		"undeclared":  {Visibility: scope.Household, Catalog: "senders", EntryKey: "a", Op: OpHide},
		"op":          {Visibility: scope.Household, Catalog: "merchants", EntryKey: "a", Op: "rename"},
		"visibility":  {Visibility: "public", Catalog: "merchants", EntryKey: "a", Op: OpHide},
		"key":         {Visibility: scope.Household, Catalog: "merchants", EntryKey: "A B", Op: OpHide},
		"value key":   {Visibility: scope.Household, Catalog: "merchants", EntryKey: "a", Op: OpAdd, Value: map[string]any{"key": "b"}},
		"patch key":   {Visibility: scope.Household, Catalog: "merchants", EntryKey: "a", Op: OpPatch, Value: map[string]any{"key": "a"}},
		"value size": {Visibility: scope.Household, Catalog: "merchants", EntryKey: "a", Op: OpPatch,
			Value: map[string]any{"category": strings.Repeat("x", MaxOverrideValue)}},
	} {
		_, err := put(hh.A, o)
		want := ErrInvalidOverride
		if name == "legal table" || name == "undeclared" {
			want = ErrNotOverridable
		}
		if !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", name, err, want)
		}
	}
	// The table's own rules hold for a write that skips the store.
	err = d.InScope(ctx, hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO catalog_overrides (owner_id, household_id, catalog, entry_key, op, value)
			VALUES ($1, $2, 'merchants', 'x', 'patch', '[]')`, hh.A.UserID, hh.A.HouseholdID)
		return err
	})
	if err == nil {
		t.Error("a value that is no object was stored")
	}
	err = d.InScope(ctx, hh.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO catalog_overrides (owner_id, household_id, catalog, entry_key, op)
			VALUES ($1, $2, 'merchants', 'x', 'hide')`, hh.A.UserID, hh.A.HouseholdID)
		return err
	})
	if err == nil {
		t.Error("B wrote an override as A")
	}
}

func TestStoreIsolation(t *testing.T) {
	d := dbtest.New(t)
	reg := NewRegistry()
	reg.Declare(merchantsKind)
	s := Store{Kinds: reg}
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, sc scope.Scope, vis scope.Visibility) (uuid.UUID, error) {
			o, err := s.Put(ctx, tx, sc, Override{Visibility: vis, Catalog: "merchants", EntryKey: "k-" + string(vis), Op: OpHide})
			return o.ID, err
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM catalog_overrides WHERE id = $1`, id).Scan(&n)
			return n > 0, err
		})
}
