package refs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Key points at one record: a subject kind ("document", "email", "transaction", …) and its id.
type Key struct {
	Kind string
	ID   uuid.UUID
}

// String is the "kind:uuid" form used in agent citations and evidence links.
func (k Key) String() string { return k.Kind + ":" + k.ID.String() }

// ParseKey reads the "kind:uuid" form.
func ParseKey(s string) (Key, error) {
	kind, id, ok := strings.Cut(s, ":")
	if !ok || kind == "" {
		return Key{}, fmt.Errorf("refs: %q is not kind:id", s)
	}
	u, err := uuid.Parse(id)
	if err != nil {
		return Key{}, fmt.Errorf("refs: %q: %w", s, err)
	}
	return Key{Kind: kind, ID: u}, nil
}

// Ref is a resolved record as the UI shows it: a title and an in-app link. The resolver decides
// what a title may reveal; a mail-derived entity shared with the household resolves its source
// email to "from mail of <owner>" without content (§9.11).
type Ref struct {
	Kind       string           `json:"kind"`
	ID         uuid.UUID        `json:"id"`
	Title      string           `json:"title"`
	URL        string           `json:"url"`
	Visibility scope.Visibility `json:"visibility"`
	// Name, Date (YYYY-MM-DD) and Amount/Currency are the record's facts for a client to label it
	// in the reader's locale («REWE · 06.11. · −64,20 €»); Title stays the plain text for agents.
	// Empty for kinds whose resolver does not set them.
	Name     string `json:"name,omitempty"`
	Date     string `json:"date,omitempty"`
	Amount   string `json:"amount,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// Key returns the ref's key.
func (r Ref) Key() Key { return Key{Kind: r.Kind, ID: r.ID} }

// Resolver turns ids of one subject kind into refs. It runs inside the viewer's scope (tx has
// app.user_id set): ids the viewer may not see are simply absent from the result, never an
// error, so a citation cannot reveal that a hidden record exists.
type Resolver interface {
	SubjectKind() string
	Resolve(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]Ref, error)
}

// ErrUnknownKind is returned for a key whose kind has no resolver.
var ErrUnknownKind = errors.New("refs: unknown subject kind")

// Registry resolves keys of mixed kinds by dispatching to each kind's Resolver.
type Registry struct {
	byKind map[string]Resolver
}

// NewRegistry builds a registry; two resolvers for one kind, or one whose kind is no subject kind
// (ValidKindName), are a wiring bug.
func NewRegistry(resolvers ...Resolver) (*Registry, error) {
	r := &Registry{byKind: map[string]Resolver{}}
	for _, res := range resolvers {
		kind := res.SubjectKind()
		if kind == "" {
			return nil, errors.New("refs: resolver with an empty subject kind")
		}
		if !ValidKindName(kind) {
			return nil, fmt.Errorf("refs: resolver kind %q is not a subject kind", kind)
		}
		if _, dup := r.byKind[kind]; dup {
			return nil, fmt.Errorf("refs: two resolvers for %q", kind)
		}
		r.byKind[kind] = res
	}
	return r, nil
}

// Kinds lists the registered subject kinds, sorted.
func (r *Registry) Kinds() []string {
	out := make([]string, 0, len(r.byKind))
	for k := range r.byKind {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Resolve resolves keys, calling each resolver once with its ids. The result follows the order
// of keys, without duplicates and without the keys the viewer cannot see. A kind without a
// resolver fails the whole call: it means a module emitted citations it cannot render.
func (r *Registry) Resolve(ctx context.Context, tx pgx.Tx, keys []Key) ([]Ref, error) {
	ids := map[string][]uuid.UUID{}
	var kinds []string
	seen := map[Key]bool{}
	for _, k := range keys {
		if seen[k] {
			continue
		}
		seen[k] = true
		if _, ok := r.byKind[k.Kind]; !ok {
			return nil, fmt.Errorf("%w: %q", ErrUnknownKind, k.Kind)
		}
		if _, ok := ids[k.Kind]; !ok {
			kinds = append(kinds, k.Kind)
		}
		ids[k.Kind] = append(ids[k.Kind], k.ID)
	}

	found := map[Key]Ref{}
	for _, kind := range kinds {
		refs, err := r.byKind[kind].Resolve(ctx, tx, ids[kind])
		if err != nil {
			return nil, fmt.Errorf("refs: resolve %s: %w", kind, err)
		}
		for _, ref := range refs {
			// A resolver answering for ids it was not asked about is ignored rather than trusted.
			if ref.Kind == kind && slices.Contains(ids[kind], ref.ID) {
				found[ref.Key()] = ref
			}
		}
	}

	out := make([]Ref, 0, len(found))
	done := map[Key]bool{}
	for _, k := range keys {
		if ref, ok := found[k]; ok && !done[k] {
			out = append(out, ref)
			done[k] = true
		}
	}
	return out, nil
}
