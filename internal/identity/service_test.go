package identity

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

const (
	owner  = "owner@example.test"
	spouse = "spouse@example.test"
)

func newSeeded(t *testing.T, d DB, members ...string) *Service {
	t.Helper()
	if len(members) == 0 {
		members = []string{owner, spouse}
	}
	svc := NewService(d, Config{Members: members, HouseholdName: "Test"}, clock.System{}, discard)
	if err := svc.Seed(context.Background()); err != nil {
		t.Fatalf("seed: %v", err)
	}
	return svc
}

func TestSeedIsIdempotentAndMakesFirstMemberOwner(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)
	if err := svc.Seed(ctx); err != nil {
		t.Fatalf("second seed: %v", err)
	}
	// Adding a member later joins the same household.
	svc2 := NewService(d, Config{Members: []string{owner, spouse, "late@example.test"}}, clock.System{}, discard)
	if err := svc2.Seed(ctx); err != nil {
		t.Fatalf("seed with new member: %v", err)
	}
	type row struct {
		email, role string
		household   uuid.UUID
	}
	var rows []row
	var households int
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM households`).Scan(&households); err != nil {
			return err
		}
		rs, err := tx.Query(ctx, `SELECT email, role, household_id FROM users ORDER BY email`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.email, &r.role, &r.household); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if households != 1 {
		t.Errorf("households = %d, want 1", households)
	}
	// The first household stores the installation's country and zone from its creation (NOT NULL since
	// the contract release, T10).
	if st := storedOf(t, d, rows[0].household); str(st.country) != "DE" || str(st.timezone) != "Europe/Berlin" {
		t.Errorf("stored settings %s %s", str(st.country), str(st.timezone))
	}
	want := map[string]string{owner: "owner", spouse: "member", "late@example.test": "member"}
	if len(rows) != len(want) {
		t.Fatalf("users = %+v", rows)
	}
	for _, r := range rows {
		if want[r.email] != r.role || r.household != rows[0].household {
			t.Errorf("user %+v unexpected", r)
		}
	}
}

func TestSeedNeedsMembers(t *testing.T) {
	svc := NewService(nil, Config{}, clock.System{}, discard)
	if err := svc.Seed(context.Background()); err == nil {
		t.Fatal("seed without members succeeded")
	}
}

func TestResolveUserBindingRules(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)

	// First login of the owner binds the sub.
	first, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "sub-owner", Email: "Owner@Example.test", EmailVerified: true, Name: "Owner Name"})
	if err != nil || !first.Valid() {
		t.Fatalf("first login: %v %+v", err, first)
	}

	tests := []struct {
		name    string
		claims  httpx.Claims
		wantErr error
		wantID  uuid.UUID // uuid.Nil = do not check
	}{
		{"bound sub resolves by sub only, even with another email", httpx.Claims{Subject: "sub-owner", Email: "other@example.test"}, nil, first.UserID},
		{"unverified email is rejected", httpx.Claims{Subject: "sub-spouse", Email: spouse, EmailVerified: false}, httpx.ErrUnknownUser, uuid.Nil},
		{"email not in the household", httpx.Claims{Subject: "sub-x", Email: "stranger@example.test", EmailVerified: true}, httpx.ErrUnknownUser, uuid.Nil},
		{"second account claiming a bound email", httpx.Claims{Subject: "sub-evil", Email: owner, EmailVerified: true}, httpx.ErrUnknownUser, uuid.Nil},
		{"empty subject", httpx.Claims{Email: spouse, EmailVerified: true}, httpx.ErrUnknownUser, uuid.Nil},
		{"spouse binds on first verified login", httpx.Claims{Subject: "sub-spouse", Email: spouse, EmailVerified: true}, nil, uuid.Nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := svc.ResolveUser(ctx, tc.claims)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantErr == nil && (!got.Valid() || got.HouseholdID != first.HouseholdID) {
				t.Errorf("scope = %+v, want same household %s", got, first.HouseholdID)
			}
			if tc.wantID != uuid.Nil && got.UserID != tc.wantID {
				t.Errorf("user = %s, want %s", got.UserID, tc.wantID)
			}
		})
	}

	me, err := svc.Me(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if me.DisplayName != "Owner Name" || me.Email != owner || me.Role != RoleOwner {
		t.Errorf("me after binding = %+v", me)
	}
}

// The first page load after the first sign-in sends many requests at once, each resolving the
// same new sub: every one of them gets the member (one binds, the others find the binding), none
// answers 403 not_a_member.
func TestResolveUserFirstLoginConcurrent(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)
	claims := httpx.Claims{Subject: "sub-spouse-race", Email: spouse, EmailVerified: true}
	var wg sync.WaitGroup
	errs := make([]error, 12)
	got := make([]scope.Scope, len(errs))
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A fresh service per request: no shared cache, as on several replicas.
			got[i], errs[i] = NewService(d, svc.cfg, clock.System{}, discard).ResolveUser(ctx, claims)
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil || !got[i].Valid() || got[i].UserID != got[0].UserID {
			t.Fatalf("request %d: %+v %v", i, got[i], err)
		}
	}
}

func TestResolveUserRejectsEmailRemovedFromConfig(t *testing.T) {
	d := dbtest.New(t)
	newSeeded(t, d)
	// The spouse row exists, but the running config no longer lists them.
	svc := NewService(d, Config{Members: []string{owner}}, clock.System{}, discard)
	_, err := svc.ResolveUser(context.Background(), httpx.Claims{Subject: "s", Email: spouse, EmailVerified: true})
	if !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("err = %v, want ErrUnknownUser", err)
	}
}

// countingDB fakes AsSystem to count round trips and return a fixed scope.
type countingDB struct {
	DB
	calls int
}

func (c *countingDB) AsSystem(ctx context.Context, _ string, fn func(pgx.Tx) error) error {
	c.calls++
	return fn(fakeTx{})
}

type fakeTx struct{ pgx.Tx }

type fakeRow struct{ id, household uuid.UUID }

func (r fakeRow) Scan(dest ...any) error {
	*(dest[0].(*uuid.UUID)) = r.id
	*(dest[1].(*uuid.UUID)) = r.household
	return nil
}

var fixedRow = fakeRow{id: uuid.New(), household: uuid.New()}

func (fakeTx) QueryRow(context.Context, string, ...any) pgx.Row { return fixedRow }

func TestResolveUserCachesBySubject(t *testing.T) {
	db := &countingDB{}
	fc := clock.NewFake(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	svc := NewService(db, Config{Members: []string{owner}, CacheTTL: time.Minute}, fc, discard)
	ctx := context.Background()
	for range 3 {
		if _, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "s"}); err != nil {
			t.Fatal(err)
		}
	}
	if db.calls != 1 {
		t.Fatalf("db calls = %d, want 1 (cached)", db.calls)
	}
	fc.Advance(2 * time.Minute)
	if _, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "s"}); err != nil {
		t.Fatal(err)
	}
	if db.calls != 2 {
		t.Fatalf("db calls after expiry = %d, want 2", db.calls)
	}
}

func TestMeAndUpdate(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)
	a, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "a", Email: owner, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	b, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "b", Email: spouse, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}

	me, err := svc.Me(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	// A newly seeded member starts in the default language (users.locale DEFAULT 'en').
	if me.Locale != DefaultLocale || me.Household.Name != "Test" || len(me.Household.Members) != 2 || me.Household.Members[0].ID != a.UserID {
		t.Fatalf("me = %+v", me)
	}

	ru, name := LocaleRU, "  Anna  "
	me, err = svc.Update(ctx, a, Patch{Locale: &ru, DisplayName: &name})
	if err != nil {
		t.Fatal(err)
	}
	if me.Locale != LocaleRU || me.DisplayName != "Anna" || me.LLMFallbackPrivate {
		t.Errorf("after update = %+v", me)
	}
	optIn := true
	if me, err = svc.Update(ctx, a, Patch{LLMFallbackPrivate: &optIn}); err != nil || !me.LLMFallbackPrivate || me.Locale != LocaleRU {
		t.Errorf("opt-in = %+v, %v", me, err)
	}
	// B's view is unchanged except for A's name.
	other, err := svc.Me(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if other.Locale != DefaultLocale || other.Household.Members[0].DisplayName != "Anna" || other.LLMFallbackPrivate {
		t.Errorf("spouse view = %+v", other)
	}

	bad, empty := Locale("nl"), " "
	tests := []struct {
		name   string
		patch  Patch
		fields []string
	}{
		{"unknown locale", Patch{Locale: &bad}, []string{"locale"}},
		{"blank name", Patch{DisplayName: &empty}, []string{"display_name"}},
		{"both", Patch{Locale: &bad, DisplayName: &empty}, []string{"locale", "display_name"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Update(ctx, a, tc.patch)
			var verr *ValidationError
			if !errors.As(err, &verr) || len(verr.Fields) != len(tc.fields) {
				t.Fatalf("err = %v", err)
			}
			for i, f := range tc.fields {
				if verr.Fields[i].Field != f {
					t.Errorf("field %d = %s, want %s", i, verr.Fields[i].Field, f)
				}
			}
		})
	}

	// A scope of someone who is not a user sees nothing.
	if _, err := svc.Me(ctx, scope.Scope{UserID: uuid.New(), HouseholdID: a.HouseholdID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown user: err = %v, want ErrNotFound", err)
	}
	if _, err := svc.Update(ctx, scope.Scope{UserID: uuid.New(), HouseholdID: a.HouseholdID}, Patch{Locale: &ru}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown user update: err = %v, want ErrNotFound", err)
	}
}

// TestResolveSubjectNeverBinds: the MCP OAuth path (§9.70) resolves only a sub bound by an app
// login; a verified, seeded email does not bind there.
func TestResolveSubjectNeverBinds(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)
	if _, err := svc.ResolveSubject(ctx, "sub-owner"); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("unbound sub: %v, want ErrUnknownUser", err)
	}
	if _, err := svc.ResolveSubject(ctx, ""); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("empty sub: %v", err)
	}
	bound, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "sub-owner", Email: owner, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.ResolveSubject(ctx, "sub-owner")
	if err != nil || got != bound {
		t.Fatalf("bound sub = %+v, %v; want %+v", got, err, bound)
	}
	// Still nothing bound for the spouse by asking.
	if _, err := svc.ResolveSubject(ctx, "sub-spouse"); !errors.Is(err, httpx.ErrUnknownUser) {
		t.Fatalf("spouse: %v", err)
	}
	var subs int
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM users WHERE oidc_sub IS NOT NULL`).Scan(&subs)
	}); err != nil {
		t.Fatal(err)
	}
	if subs != 1 {
		t.Fatalf("bound subs = %d, want 1", subs)
	}
}

// TestMemberCannotRebindOIDCSub: lh_guard_user (20270203210000 names the renamed column) keeps
// oidc_sub out of a member's own UPDATE, while the profile fields stay editable.
func TestMemberCannotRebindOIDCSub(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	svc := newSeeded(t, d)
	sc, err := svc.ResolveUser(ctx, httpx.Claims{Subject: "sub-owner", Email: owner, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	err = d.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET oidc_sub = 'sub-stolen' WHERE id = $1`, sc.UserID)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "only profile fields are user-editable") {
		t.Fatalf("a member's own oidc_sub update: %v, want the guard's refusal", err)
	}
	err = d.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = 'Owner' WHERE id = $1`, sc.UserID)
		return err
	})
	if err != nil {
		t.Fatalf("profile update: %v", err)
	}
	if got, err := svc.ResolveSubject(ctx, "sub-owner"); err != nil || got != sc {
		t.Fatalf("binding after the refused update = %+v, %v", got, err)
	}
}

func TestParseLocale(t *testing.T) {
	for in, want := range map[string]Locale{"ru": LocaleRU, "en": LocaleEN, "": LocaleEN, "de": Locale("de"), "nl": LocaleEN, "RU": LocaleEN} {
		if got := ParseLocale(in); got != want {
			t.Errorf("ParseLocale(%q) = %s, want %s", in, got, want)
		}
	}
}
