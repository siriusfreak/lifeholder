package identity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestShellPrefsArePerMemberAndPrivate(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	svc := NewService(d, Config{Members: []string{"a@example.test"}}, clock.System{}, discard)

	p, err := svc.ShellPrefs(ctx, hh.A)
	if err != nil || p.Saved || len(p.Pinned) != 0 || len(p.Hidden) != 0 {
		t.Fatalf("defaults %+v %v", p, err)
	}
	saved, err := svc.SaveShellPrefs(ctx, hh.B, ShellPrefs{Pinned: []string{"tasks", "money", "tasks"},
		Hidden: []string{"invest", "tax", "money"}})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicates go, and a module both pinned and hidden stays pinned.
	if !saved.Saved || !slices.Equal(saved.Pinned, []string{"tasks", "money"}) || !slices.Equal(saved.Hidden, []string{"invest", "tax"}) {
		t.Errorf("saved %+v", saved)
	}
	got, err := svc.ShellPrefs(ctx, hh.B)
	if err != nil || !got.Saved || !slices.Equal(got.Hidden, []string{"invest", "tax"}) {
		t.Errorf("read back %+v %v", got, err)
	}
	// The spouse's choice is not the owner's.
	if a, _ := svc.ShellPrefs(ctx, hh.A); a.Saved {
		t.Errorf("A sees B's prefs %+v", a)
	}
	for _, bad := range []ShellPrefs{{Pinned: []string{"Money"}},
		{Hidden: []string{strings.Repeat("a", 41)}}, {Hidden: make([]string, 65)}} {
		var verr *ValidationError
		if _, err := svc.SaveShellPrefs(ctx, hh.A, bad); !errors.As(err, &verr) {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, _ scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		if _, err := tx.Exec(ctx, `DELETE FROM user_prefs WHERE owner_id = lh_user_id()`); err != nil {
			return uuid.Nil, err
		}
		err := tx.QueryRow(ctx, `INSERT INTO user_prefs (owner_id, household_id, visibility) VALUES (lh_user_id(), lh_household_id(), $1)
			RETURNING id`, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var ok bool
		err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_prefs WHERE id = $1)`, id).Scan(&ok)
		return ok, err
	}, dbtest.PrivateOnly())
}

// The HTTP layer: a Profiles without the prefs store answers 501; the real service round-trips.
func TestShellPrefsHTTP(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	rec := httptest.NewRecorder()
	newMux(&fakeProfiles{}, sc).ServeHTTP(rec, httptest.NewRequest("GET", "/api/identity/prefs", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Errorf("fake without store: %d", rec.Code)
	}

	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	svc := NewService(d, Config{Members: []string{"a@example.test"}}, clock.System{}, discard)
	mux := newMux(svc, hh.A)
	put := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("PUT", "/api/identity/prefs", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("X-Lifeholder-CSRF", "1")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	// A client of before stage 2 still sends landing: it is accepted and ignored.
	if rec := put(`{"landing":"today","pinned":["tasks"],"hidden":["invest"]}`); rec.Code != http.StatusOK ||
		strings.Contains(rec.Body.String(), `landing`) || !strings.Contains(rec.Body.String(), `"saved":true`) {
		t.Errorf("put %d %s", rec.Code, rec.Body)
	}
	if rec := put(`{"pinned":["Money"],"hidden":[]}`); rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("bad module id %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/identity/prefs", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"hidden":["invest"]`) {
		t.Errorf("get %d %s", rec.Code, rec.Body)
	}
}
