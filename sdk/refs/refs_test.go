package refs

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// mapResolver resolves from a fixed map; ids not in it are invisible to the viewer.
type mapResolver struct {
	kind  string
	refs  map[uuid.UUID]Ref
	calls [][]uuid.UUID
	err   error
	extra *Ref
}

func (m *mapResolver) SubjectKind() string { return m.kind }

func (m *mapResolver) Resolve(_ context.Context, _ pgx.Tx, ids []uuid.UUID) ([]Ref, error) {
	m.calls = append(m.calls, ids)
	if m.err != nil {
		return nil, m.err
	}
	var out []Ref
	for _, id := range ids {
		if r, ok := m.refs[id]; ok {
			out = append(out, r)
		}
	}
	if m.extra != nil {
		out = append(out, *m.extra)
	}
	return out, nil
}

func TestRegistryResolve(t *testing.T) {
	d1, d2, hidden, tx1 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	docs := &mapResolver{kind: "document", refs: map[uuid.UUID]Ref{
		d1: {Kind: "document", ID: d1, Title: "Steuerbescheid 2025", URL: "/documents/" + d1.String(), Visibility: scope.Household},
		d2: {Kind: "document", ID: d2, Title: "Arztrechnung", URL: "/documents/" + d2.String(), Visibility: scope.Private},
	}}
	stranger := uuid.New()
	txs := &mapResolver{kind: "transaction", refs: map[uuid.UUID]Ref{
		tx1: {Kind: "transaction", ID: tx1, Title: "REWE −12,50 €", URL: "/money/tx/" + tx1.String(), Visibility: scope.Household},
	}, extra: &Ref{Kind: "transaction", ID: stranger, Title: "not asked for"}}
	reg, err := NewRegistry(docs, txs)
	if err != nil {
		t.Fatal(err)
	}

	got, err := reg.Resolve(context.Background(), nil, []Key{
		{"transaction", tx1}, {"document", d2}, {"document", hidden}, {"document", d1}, {"document", d2},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Key{{"transaction", tx1}, {"document", d2}, {"document", d1}}
	if len(got) != len(want) {
		t.Fatalf("refs %+v", got)
	}
	for i, k := range want {
		if got[i].Key() != k {
			t.Fatalf("ref %d is %v, want %v", i, got[i].Key(), k)
		}
	}
	if len(docs.calls) != 1 || len(docs.calls[0]) != 3 || len(txs.calls) != 1 {
		t.Fatalf("one batched call per kind, deduplicated: docs %v txs %v", docs.calls, txs.calls)
	}
	if got, _ := reg.Resolve(context.Background(), nil, nil); len(got) != 0 {
		t.Fatal("no keys, no refs")
	}
	if k := reg.Kinds(); len(k) != 2 || k[0] != "document" {
		t.Fatalf("kinds %v", k)
	}
}

func TestRegistryErrors(t *testing.T) {
	failing := &mapResolver{kind: "email", err: errors.New("db down")}
	reg, err := NewRegistry(failing)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Resolve(context.Background(), nil, []Key{{"invoice", uuid.New()}}); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
	if _, err := reg.Resolve(context.Background(), nil, []Key{{"email", uuid.New()}}); err == nil {
		t.Fatal("resolver error must surface")
	}
	if _, err := NewRegistry(&mapResolver{kind: "a"}, &mapResolver{kind: "a"}); err == nil {
		t.Fatal("duplicate kind")
	}
	if _, err := NewRegistry(&mapResolver{}); err == nil {
		t.Fatal("empty kind")
	}
}

func TestKeyRoundTrip(t *testing.T) {
	k := Key{Kind: "document", ID: uuid.New()}
	got, err := ParseKey(k.String())
	if err != nil || got != k {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"", "document", ":" + k.ID.String(), "document:not-a-uuid"} {
		if _, err := ParseKey(bad); err == nil {
			t.Errorf("ParseKey(%q) must fail", bad)
		}
	}
}
