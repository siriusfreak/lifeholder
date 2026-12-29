package catalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors of the override store.
var (
	// ErrNotOverridable: the catalogue is not declared, or its kind is not Overridable (a legal
	// table).
	ErrNotOverridable = errors.New("catalog: the catalogue takes no overrides")
	// ErrInvalidOverride: an override that is malformed (op, key, value).
	ErrInvalidOverride = errors.New("catalog: invalid override")
)

// Store reads and writes catalog_overrides in the caller's transaction, under its RLS: a member
// sees the household's overrides and their own private ones, and writes only their own. Kinds is
// the registry that says which catalogues take overrides (nil: catalog.Kinds).
type Store struct {
	Kinds *Registry
}

const overrideColumns = `id, owner_id, visibility, catalog, entry_key, op, value, created_at, updated_at`

// MaxOverrideValue bounds the JSON of an override's value: one catalogue entry (a merchant with its
// patterns, a sender), never a list of them. Every member's catalogue reads the household's
// overrides, so the store refuses what no entry needs (the column itself has no bound).
const MaxOverrideValue = 8 << 10

// List returns the overrides of catalogue id that the caller sees, oldest change first.
func (s Store) List(ctx context.Context, tx pgx.Tx, id string) ([]Override, error) {
	rows, err := tx.Query(ctx, `SELECT `+overrideColumns+` FROM catalog_overrides
		WHERE household_id = lh_household_id() AND catalog = $1 ORDER BY updated_at, id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Override, error) {
		var o Override
		var vis, op string
		var raw []byte
		if err := row.Scan(&o.ID, &o.OwnerID, &vis, &o.Catalog, &o.EntryKey, &op, &raw, &o.CreatedAt, &o.UpdatedAt); err != nil {
			return o, err
		}
		o.Visibility, o.Op = scope.Visibility(vis), Op(op)
		if err := json.Unmarshal(raw, &o.Value); err != nil {
			return o, fmt.Errorf("catalog_overrides %s: value: %w", o.ID, err)
		}
		return o, nil
	})
}

// Put stores the caller's override of o.Catalog / o.EntryKey, replacing the caller's previous
// one of the same key. o.ID, o.OwnerID and the times are set from the stored row.
func (s Store) Put(ctx context.Context, tx pgx.Tx, sc scope.Scope, o Override) (Override, error) {
	if err := s.check(o); err != nil {
		return Override{}, err
	}
	value := o.Value
	if value == nil || o.Op == OpHide {
		value = map[string]any{}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return Override{}, fmt.Errorf("%w: value: %v", ErrInvalidOverride, err)
	}
	if len(raw) > MaxOverrideValue {
		return Override{}, fmt.Errorf("%w: value of %d bytes, at most %d", ErrInvalidOverride, len(raw), MaxOverrideValue)
	}
	err = tx.QueryRow(ctx, `INSERT INTO catalog_overrides (owner_id, household_id, visibility, catalog, entry_key, op, value)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (household_id, catalog, entry_key, owner_id) DO UPDATE
		SET visibility = EXCLUDED.visibility, op = EXCLUDED.op, value = EXCLUDED.value, updated_at = now()
		RETURNING id, owner_id, created_at, updated_at`,
		sc.UserID, sc.HouseholdID, string(o.Visibility), o.Catalog, o.EntryKey, string(o.Op), raw,
	).Scan(&o.ID, &o.OwnerID, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return Override{}, err
	}
	o.Value = value
	return o, nil
}

// Delete removes the caller's own override of id / key; false when there was none.
func (s Store) Delete(ctx context.Context, tx pgx.Tx, id, key string) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM catalog_overrides
		WHERE household_id = lh_household_id() AND owner_id = lh_user_id() AND catalog = $1 AND entry_key = $2`, id, key)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s Store) check(o Override) error {
	kinds := s.Kinds
	if kinds == nil {
		kinds = Kinds
	}
	if k, ok := kinds.Lookup(o.Catalog); !ok || !k.IsOverridable() {
		return fmt.Errorf("%w: %q", ErrNotOverridable, o.Catalog)
	}
	switch {
	case !o.Op.Valid():
		return fmt.Errorf("%w: op %q", ErrInvalidOverride, o.Op)
	case !o.Visibility.Valid():
		return fmt.Errorf("%w: visibility %q", ErrInvalidOverride, o.Visibility)
	case !reKey.MatchString(o.EntryKey):
		return fmt.Errorf("%w: entry key %q", ErrInvalidOverride, o.EntryKey)
	}
	if k, ok := o.Value["key"]; ok && o.Op == OpPatch {
		// Apply would skip it on every read: a patch cannot change the key.
		return fmt.Errorf("%w: a patch cannot change the key", ErrInvalidOverride)
	} else if ok && k != o.EntryKey {
		return fmt.Errorf("%w: value key %v is not the entry key", ErrInvalidOverride, k)
	}
	return nil
}
