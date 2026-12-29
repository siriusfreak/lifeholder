package catalog

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Op is what an override does to an entry.
type Op string

const (
	// OpAdd adds an entry under the key, or replaces the entries of the key.
	OpAdd Op = "add"
	// OpPatch changes fields of the key's entries (a JSON merge patch: an object merges, null
	// removes a field, anything else replaces it); nothing when the key has no entry.
	OpPatch Op = "patch"
	// OpHide removes the key's entries.
	OpHide Op = "hide"
)

// Valid reports whether o is one of the three operations.
func (o Op) Valid() bool { return o == OpAdd || o == OpPatch || o == OpHide }

// Override is one member's change to one entry of a catalogue (catalog_overrides, ADR 0004 §3):
// one per member, household, catalogue and key. A household override applies to every member, a
// private one to its owner alone.
type Override struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Catalog    string
	EntryKey   string
	Op         Op
	// Value holds the entry's fields under the names the catalogue files use: the whole entry
	// for add (its key is EntryKey), the fields to change for patch, nothing for hide.
	Value     map[string]any
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Skipped is an override Apply could not apply, with the reason; the catalogue stays as it was
// for that key.
type Skipped struct {
	Override Override
	Err      error
}

// Apply returns entries with overrides applied: the household's overrides first, then the
// caller's private ones, each group by its last change, so a member's own private override wins
// over a shared one. Overrides of a key the result has no entry for are skipped silently when they
// patch or hide (the pack may have dropped the entry); an override that does not decode into an
// entry, or whose entry fails the common checks, is returned in skipped and changes nothing.
// entries is not modified.
func Apply[E any, P EntryPtr[E]](entries []E, overrides []Override) (out []E, skipped []Skipped) {
	out = slices.Clone(entries)
	ordered := slices.Clone(overrides)
	slices.SortStableFunc(ordered, func(a, b Override) int {
		if c := cmp.Compare(rank(a.Visibility), rank(b.Visibility)); c != 0 {
			return c
		}
		if c := a.UpdatedAt.Compare(b.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
	for _, o := range ordered {
		next, err := applyOne[E, P](out, o)
		if err != nil {
			skipped = append(skipped, Skipped{Override: o, Err: err})
			continue
		}
		out = next
	}
	return out, skipped
}

// rank orders household overrides before private ones.
func rank(v scope.Visibility) int {
	if v == scope.Private {
		return 1
	}
	return 0
}

func applyOne[E any, P EntryPtr[E]](entries []E, o Override) ([]E, error) {
	if !o.Op.Valid() {
		return nil, fmt.Errorf("op %q is not add, patch or hide", o.Op)
	}
	if !reKey.MatchString(o.EntryKey) {
		return nil, fmt.Errorf("entry key %q is not [a-z0-9_.-]", o.EntryKey)
	}
	has := func(e E) bool { return P(&e).CatalogEntry().Key == o.EntryKey }
	switch o.Op {
	case OpHide:
		return slices.DeleteFunc(entries, has), nil
	case OpAdd:
		if k, ok := o.Value["key"]; ok && k != o.EntryKey {
			return nil, fmt.Errorf("value key %v is not the entry key %s", k, o.EntryKey)
		}
		fields := maps.Clone(o.Value)
		if fields == nil {
			fields = map[string]any{}
		}
		fields["key"] = o.EntryKey
		e, err := entryFrom[E, P](fields)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(entries, has)
		entries = slices.DeleteFunc(entries, has)
		if i < 0 || i > len(entries) {
			i = len(entries)
		}
		return slices.Insert(entries, i, e), nil
	}
	if _, ok := o.Value["key"]; ok {
		return nil, errors.New("a patch cannot change the key")
	}
	// A copy: a patch that fits one of the key's entries and not another changes none of them.
	entries = slices.Clone(entries)
	for i := range entries {
		if !has(entries[i]) {
			continue
		}
		fields, err := fieldsOf(entries[i])
		if err != nil {
			return nil, err
		}
		e, err := entryFrom[E, P](mergePatch(fields, o.Value))
		if err != nil {
			return nil, err
		}
		entries[i] = e
	}
	return entries, nil
}

// fieldsOf is the entry's fields under the catalogue's names.
func fieldsOf(e any) (map[string]any, error) {
	b, err := yaml.Marshal(e)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := yaml.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// entryFrom decodes fields into an entry, strictly, and runs the common entry checks.
func entryFrom[E any, P EntryPtr[E]](fields map[string]any) (E, error) {
	var e E
	b, err := yaml.Marshal(fields)
	if err != nil {
		return e, err
	}
	if err := decodeStrict(b, &e); err != nil {
		return e, err
	}
	if err := checkEntry(P(&e).CatalogEntry(), nil, false); err != nil {
		return e, err
	}
	return e, nil
}

// mergePatch applies patch to target as RFC 7396 does: objects merge, null removes, anything else
// replaces. target is modified.
func mergePatch(target, patch map[string]any) map[string]any {
	for k, v := range patch {
		if v == nil {
			delete(target, k)
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			if tm, ok := target[k].(map[string]any); ok {
				target[k] = mergePatch(tm, pm)
				continue
			}
			target[k] = mergePatch(map[string]any{}, pm)
			continue
		}
		target[k] = v
	}
	return target
}
