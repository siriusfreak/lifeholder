package search

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestSearchScopes(t *testing.T) {
	for _, hybrid := range []bool{false, true} {
		name := map[bool]string{false: "fulltext", true: "hybrid"}[hybrid]
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, hybrid)
			ctx := context.Background()
			a, b := f.hh.A, f.hh.B
			aPrivate := f.note(t, a, scope.Private, "de", "Rechnung Malermeister Krüger für den Flur, 860 Euro")
			aShared := f.note(t, a, scope.Household, "de", "Rechnung Sanitär Öztürk, Bad-Armatur, 780 Euro")
			bPrivate := f.note(t, b, scope.Private, "de", "Rechnung Elektro Schmidt, Steckdosen, 500 Euro")
			mailID := uuid.New()
			f.mails.set(mailID, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"Ihre Rechnung vom Elektro Schmidt"}})
			if _, err := f.index.Index(ctx, a, "email", mailID); err != nil {
				t.Fatal(err)
			}
			if hybrid {
				for _, s := range []scope.Scope{a, b} {
					if _, _, err := f.index.EmbedPending(ctx, s, 5); err != nil {
						t.Fatal(err)
					}
				}
			}
			want := map[bool]Mode{false: ModeFullText, true: ModeHybrid}[hybrid]

			tests := []struct {
				name string
				as   scope.Scope
				q    Query
				want []uuid.UUID
			}{
				{"A sees own and shared", a, Query{Text: "Rechnung"}, []uuid.UUID{aPrivate, aShared, mailID}},
				{"B never sees A's private note or A's mail", b, Query{Text: "Rechnung"}, []uuid.UUID{aShared, bPrivate}},
				{"B mine", b, Query{Text: "Rechnung", Scope: ScopeMine}, []uuid.UUID{bPrivate}},
				{"B household", b, Query{Text: "Rechnung", Scope: ScopeHousehold}, []uuid.UUID{aShared}},
				{"A mine includes own shared", a, Query{Text: "Rechnung", Scope: ScopeMine}, []uuid.UUID{aPrivate, aShared, mailID}},
				{"kinds filter", a, Query{Text: "Rechnung", Kinds: []string{"email"}}, []uuid.UUID{mailID}},
				// B's query for A's mail text finds only B's own note.
				{"B looking for A's mail", b, Query{Text: "Elektro Schmidt"}, []uuid.UUID{bPrivate}},
			}
			for _, tc := range tests {
				t.Run(tc.name, func(t *testing.T) {
					res := f.search(t, tc.as, tc.q)
					if res.Mode != want {
						t.Fatalf("mode %s, want %s", res.Mode, want)
					}
					got := hitIDs(res)
					// The vector side may add weaker neighbours; full-text matches must all be there
					// and nothing outside the expected visibility may appear.
					for _, id := range tc.want {
						if !slices.Contains(got, id) {
							t.Fatalf("missing %v in %v", id, got)
						}
					}
					for _, id := range got {
						if !slices.Contains(tc.want, id) {
							if hybrid && visibleTo(tc.as, id, a, aPrivate, aShared, bPrivate, mailID, tc.q) {
								continue
							}
							t.Fatalf("unexpected hit %v (want %v)", id, tc.want)
						}
					}
					for _, h := range res.Hits {
						if h.Mine != (ownerOf(h.Ref.ID, a, b, aPrivate, aShared, mailID) == tc.as.UserID) {
							t.Fatalf("mine flag wrong for %v", h.Ref.ID)
						}
					}
				})
			}
		})
	}
}

// visibleTo says whether an extra hybrid neighbour is still one the caller may see under q's scope.
func visibleTo(as scope.Scope, id uuid.UUID, a scope.Scope, aPrivate, aShared, bPrivate, mail uuid.UUID, q Query) bool {
	mine := (as == a && (id == aPrivate || id == aShared || id == mail)) || (as != a && id == bPrivate)
	shared := id == aShared
	kindOK := len(q.Kinds) == 0 || (slices.Contains(q.Kinds, "email") == (id == mail))
	switch q.Scope {
	case ScopeMine:
		return mine && kindOK
	case ScopeHousehold:
		return shared && kindOK
	}
	return (mine || shared) && kindOK
}

func ownerOf(id uuid.UUID, a, b scope.Scope, aIDs ...uuid.UUID) uuid.UUID {
	if slices.Contains(aIDs, id) {
		return a.UserID
	}
	return b.UserID
}

func TestSearchStemsAcrossLanguages(t *testing.T) {
	f := newFixture(t, false)
	a := f.hh.A
	de := f.note(t, a, scope.Private, "de", "Die Rechnungen für die Steuererklärung liegen im Ordner.")
	ru := f.note(t, a, scope.Private, "ru", "Квитанции об оплате детского сада за октябрь")
	en := f.note(t, a, scope.Private, "en", "Dividends were paid by the broker")
	tests := []struct {
		q    string
		want uuid.UUID
	}{
		{"Rechnung", de},
		{"квитанция", ru},
		{"dividend", en},
		{"Steuererklärung", de},
	}
	for _, tc := range tests {
		got := hitIDs(f.search(t, a, Query{Text: tc.q}))
		if len(got) != 1 || got[0] != tc.want {
			t.Fatalf("%q: got %v, want %v", tc.q, got, tc.want)
		}
	}
}

func TestSearchRanksAndDropsUnresolvable(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := f.hh.A
	best := f.note(t, a, scope.Private, "en", "garden hose warranty card", "warranty until 2028 for the garden hose")
	weak := f.note(t, a, scope.Private, "en", "the vacuum cleaner has a warranty")
	hidden := f.note(t, a, scope.Private, "en", "garden hose warranty receipt")
	if _, _, err := f.index.EmbedPending(ctx, a, 5); err != nil {
		t.Fatal(err)
	}
	f.refs.hidden[hidden] = true
	res := f.search(t, a, Query{Text: "garden hose warranty"})
	got := hitIDs(res)
	if len(got) < 2 || got[0] != best || slices.Contains(got, hidden) || !slices.Contains(got, weak) {
		t.Fatalf("got %v (best %v weak %v hidden %v)", got, best, weak, hidden)
	}
	if res.Hits[0].Score <= res.Hits[1].Score {
		t.Fatal("scores not descending")
	}
	if res.Hits[0].Snippet == "" || res.Hits[0].Ref.Title == "" {
		t.Fatalf("hit %+v", res.Hits[0])
	}
	if got := f.search(t, a, Query{Text: "garden hose warranty", Limit: 1}); len(got.Hits) != 1 {
		t.Fatalf("limit 1 gave %d hits", len(got.Hits))
	}
}

func TestSearchErrors(t *testing.T) {
	f := newFixture(t, false)
	if _, err := f.svc.Search(context.Background(), scope.Scope{}, Query{Text: "x"}); !errors.Is(err, scope.ErrMissing) {
		t.Fatalf("no scope: %v", err)
	}
	if _, err := f.svc.Search(context.Background(), f.hh.A, Query{Text: ""}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty: %v", err)
	}
	// websearch syntax that is not a valid query still answers (no 500 for odd input).
	if _, err := f.svc.Search(context.Background(), f.hh.A, Query{Text: `"unclosed -- OR ( & !`}); err != nil {
		t.Fatalf("odd input: %v", err)
	}
}
