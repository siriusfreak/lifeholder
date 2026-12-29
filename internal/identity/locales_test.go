package identity

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Locales through the registry (ADR 0009 §1, §3): users.locale and households.locale_default are
// locales the registry offers, Me carries the tag, and the household has content languages.

// localesFiles are the migrations of this change, newest last.
var localesFiles = []string{
	"20270204060000_identity_locales.sql",
	"20270204061000_share_lang_shape.sql",
	"20270204062000_export_lang_shape.sql",
}

// recorder keeps the events a service publishes.
type recorder struct{ kinds, payloads []string }

func (r *recorder) Publish(_ context.Context, _ pgx.Tx, e events.Event) error {
	r.kinds = append(r.kinds, e.Kind)
	r.payloads = append(r.payloads, string(e.Payload))
	return nil
}

func validationField(err error) string {
	var verr *ValidationError
	if !errors.As(err, &verr) || len(verr.Fields) == 0 {
		return ""
	}
	return verr.Fields[0].Field + ": " + verr.Fields[0].Message
}

// TestLocalesUpgrade is the upgrade of a deployed database: every migration but this change's, a
// household with its two members and a share link and an export as the previous release has them,
// then the migrations. The household's content languages are filled once with de, en, ru (search
// keeps Russian); the CHECKs take the shape of a locale; the Down sections restore the closed lists.
func TestLocalesUpgrade(t *testing.T) {
	e := dbtest.NewUnmigrated(t)
	ctx := context.Background()
	before := fstest.MapFS{}
	err := fs.WalkDir(migrations.FS, ".", func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || slices.Contains(localesFiles, p) || isContract(p) {
			return err
		}
		b, err := fs.ReadFile(migrations.FS, p)
		before[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range localesFiles {
		if _, err := fs.Stat(migrations.FS, f); err != nil {
			t.Fatalf("migration %s: %v", f, err)
		}
	}
	if err := db.Migrate(ctx, e.OwnerDSN, before, discard); err != nil {
		t.Fatal(err)
	}
	super, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	super.Path = "/" + e.Name
	conn, err := pgx.Connect(ctx, super.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	hid, ownerID, memberID := uuid.New(), uuid.New(), uuid.New()
	if _, err := conn.Exec(ctx, `INSERT INTO households (id, name) VALUES ($1, 'deployed')`, hid); err != nil {
		t.Fatal(err)
	}
	for _, u := range []struct {
		id                  uuid.UUID
		email, role, locale string
	}{{ownerID, "owner@example.test", "owner", "ru"}, {memberID, "member@example.test", "member", "en"}} {
		if _, err := conn.Exec(ctx, `INSERT INTO users (id, household_id, email, role, locale) VALUES ($1, $2, $3, $4, $5)`,
			u.id, hid, u.email, u.role, u.locale); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := conn.Exec(ctx, `INSERT INTO share_bundles (owner_id, household_id, title, recipient, purpose, lang, token_hash,
		token_hint, expires_at) VALUES ($1, $2, 't', 'r', 'other', 'ru', sha256('x'), 'abcd', now() + interval '1 day')`,
		ownerID, hid); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO export_runs (owner_id, household_id, preset, lang) VALUES ($1, $2, 'full', 'en')`,
		ownerID, hid); err != nil {
		t.Fatal(err)
	}

	if err := db.Migrate(ctx, e.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	var langs []string
	if err := conn.QueryRow(ctx, `SELECT content_languages FROM households WHERE id = $1`, hid).Scan(&langs); err != nil ||
		!slices.Equal(langs, []string{"de", "en", "ru"}) {
		t.Fatalf("content languages after the migration: %v %v", langs, err)
	}
	// A household made after the migration starts on the default.
	later := uuid.New()
	if _, err := conn.Exec(ctx, `INSERT INTO households (id, name) VALUES ($1, 'later')`, later); err != nil {
		t.Fatal(err)
	}
	var unset bool
	if err := conn.QueryRow(ctx, `SELECT content_languages IS NULL FROM households WHERE id = $1`, later).Scan(&unset); err != nil || !unset {
		t.Fatalf("a later household: %v %v", unset, err)
	}
	// The shapes: what the previous release wrote passes, so do other locales; anything else not.
	for _, c := range []struct {
		stmt string
		arg  uuid.UUID
		ok   bool
	}{
		{`UPDATE users SET locale = 'nl-BE' WHERE id = $1`, ownerID, true},
		{`UPDATE users SET locale = 'nl_BE' WHERE id = $1`, ownerID, false},
		{`UPDATE share_bundles SET lang = 'nl' WHERE owner_id = $1`, ownerID, true},
		{`UPDATE share_bundles SET lang = 'Dutch' WHERE owner_id = $1`, ownerID, false},
		{`UPDATE export_runs SET lang = 'nl' WHERE owner_id = $1`, ownerID, true},
		{`UPDATE export_runs SET lang = '' WHERE owner_id = $1`, ownerID, false},
		{`UPDATE households SET content_languages = '{de,"en,ru"}' WHERE id = $1`, later, false},
		{`UPDATE households SET content_languages = '{}' WHERE id = $1`, later, false},
		{`UPDATE households SET content_languages = '{nl,de,en}' WHERE id = $1`, later, true},
	} {
		_, err := conn.Exec(ctx, c.stmt, c.arg)
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", c.stmt, err)
		}
	}

	// The owner reads the filled languages through the service.
	app, err := pgx.Connect(ctx, e.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)
	svc := NewService(upgradeDB{app: app, super: conn}, Config{Members: []string{"owner@example.test"}}, clock.System{}, discard)
	me, err := svc.Me(ctx, scope.Scope{UserID: memberID, HouseholdID: hid})
	if err != nil || !slices.Equal(me.Household.Settings.ContentLanguages, []string{"de", "en", "ru"}) || me.LocaleTag != "en" {
		t.Fatalf("me = %v %s (%v)", me.Household.Settings.ContentLanguages, me.LocaleTag, err)
	}

	// The Down sections, newest first, give the closed lists back (other values first back to the
	// defaults) and drop the column.
	for i := len(localesFiles) - 1; i >= 0; i-- {
		if _, err := conn.Exec(ctx, migrationSection(t, localesFiles[i], "-- +goose Down")); err != nil {
			t.Fatalf("down %s: %v", localesFiles[i], err)
		}
	}
	var locale, share, export string
	if err := conn.QueryRow(ctx, `SELECT (SELECT locale FROM users WHERE id = $1), (SELECT lang FROM share_bundles WHERE owner_id = $1),
		(SELECT lang FROM export_runs WHERE owner_id = $1)`, ownerID).Scan(&locale, &share, &export); err != nil ||
		locale != "en" || share != "de" || export != "de" {
		t.Fatalf("after down: %s %s %s %v", locale, share, export, err)
	}
	if _, err := conn.Exec(ctx, `UPDATE users SET locale = 'de' WHERE id = $1`, ownerID); err == nil {
		t.Error("the closed list is back: de must fail")
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'households'
		AND column_name = 'content_languages'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("column after down: %d %v", n, err)
	}
}

// pair is a registry that offers only en and ru (a build without German texts).
func pair(t *testing.T) *i18n.Registry {
	t.Helper()
	r := i18n.NewRegistry(i18n.Config{})
	if _, err := r.Register("test", i18n.Interface, i18n.Messages{"a": {i18n.EN: "a", i18n.RU: "а"}}); err != nil {
		t.Fatal(err)
	}
	return r
}

// offering is a registry that offers en, ru and de (a de catalogue at full coverage).
func offering(t *testing.T) *i18n.Registry {
	t.Helper()
	r := i18n.NewRegistry(i18n.Config{})
	if _, err := r.Register("test", i18n.Interface, i18n.Messages{"a": {i18n.EN: "a", i18n.RU: "а", i18n.DE: "a"}}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMeLocaleTag(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t) // both members store ru
	svc := NewService(d, Config{Members: []string{owner}, Locales: pair(t)}, clock.System{}, discard)
	me, err := svc.Me(ctx, hh.A)
	if err != nil || me.LocaleTag != "ru" || me.Locale != LocaleRU {
		t.Fatalf("me = %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
	en := "en"
	if me, err = svc.Update(ctx, hh.A, Patch{LocaleTag: &en}); err != nil || me.LocaleTag != "en" || me.Locale != LocaleEN {
		t.Fatalf("by tag: %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
	// A tag is canonicalised; one the registry does not offer, or a disagreement, is refused.
	ru, de, upper := LocaleRU, "de", "RU"
	if me, err = svc.Update(ctx, hh.A, Patch{LocaleTag: &upper}); err != nil || me.LocaleTag != "ru" {
		t.Fatalf("upper case: %s (%v)", me.LocaleTag, err)
	}
	for name, c := range map[string]struct {
		p    Patch
		want string
	}{
		"not offered": {Patch{LocaleTag: &de}, "locale_tag: must be ru or en"},
		"not a tag":   {Patch{LocaleTag: new("deutsch")}, "locale_tag: must be ru or en"},
		"disagree":    {Patch{Locale: &ru, LocaleTag: &en}, "locale_tag: must name the same language as locale"},
		"enum":        {Patch{Locale: new(Locale("de"))}, "locale: must be ru or en"},
	} {
		if _, err := svc.Update(ctx, hh.A, c.p); validationField(err) != c.want {
			t.Errorf("%s: %v", name, err)
		}
	}
	if me, err = svc.Update(ctx, hh.A, Patch{Locale: &ru, LocaleTag: new("ru")}); err != nil || me.LocaleTag != "ru" {
		t.Fatalf("agreeing: %s (%v)", me.LocaleTag, err)
	}

	// With de offered: a member may choose it; the deprecated enum then says the household's
	// language when that is one of the pair, else en.
	wide := NewService(d, Config{Members: []string{owner}, Locales: offering(t)}, clock.System{}, discard)
	if me, err = wide.Update(ctx, hh.B, Patch{LocaleTag: &de}); err != nil || me.LocaleTag != "de" || me.Locale != LocaleEN {
		t.Fatalf("de: %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
	if _, err := wide.UpdateHousehold(ctx, hh.A, HouseholdPatch{LocaleDefault: new("ru")}); err != nil {
		t.Fatal(err)
	}
	if me, err = wide.Me(ctx, hh.B); err != nil || me.LocaleTag != "de" || me.Locale != LocaleRU {
		t.Fatalf("de in a ru household: %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
	// A build that does not offer de: the stored de falls back to the household's ru, the way the
	// fallback chain goes.
	if me, err = svc.Me(ctx, hh.B); err != nil || me.LocaleTag != "ru" || me.Locale != LocaleRU {
		t.Fatalf("de not offered: %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
	// ru is a household language (the owner's production household speaks ru); de is not offered there.
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{LocaleDefault: new("de")}); validationField(err) != "locale_default: must be ru or en" {
		t.Errorf("de as the household language: %v", err)
	}
	if me, err = svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{LocaleDefault: new("ru")}); err != nil || me.Household.Settings.LocaleDefault != "ru" {
		t.Errorf("ru as the household language: %+v (%v)", me.Household.Settings, err)
	}
	// The default build offers de (I4): the stored de is the member's locale again.
	def := NewService(d, Config{Members: []string{owner}}, clock.System{}, discard)
	if me, err = def.Me(ctx, hh.B); err != nil || me.LocaleTag != "de" || me.Locale != LocaleRU {
		t.Fatalf("de in the default build: %s %s (%v)", me.LocaleTag, me.Locale, err)
	}
}

// TestSeedStartsNewMembersInTheHouseholdLanguage: a member added to HOUSEHOLD_MEMBERS later starts
// in the household's default language; the ones already there keep theirs.
func TestSeedStartsNewMembersInTheHouseholdLanguage(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	first := NewService(d, Config{Members: []string{owner}}, clock.System{}, discard)
	if err := first.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	var hid uuid.UUID
	var locale string
	read := func(email string) {
		t.Helper()
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT household_id, locale FROM users WHERE email = $1`, email).Scan(&hid, &locale)
		}); err != nil {
			t.Fatal(err)
		}
	}
	read(owner)
	if locale != "en" {
		t.Fatalf("first member = %s", locale)
	}
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET locale_default = 'ru' WHERE id = $1`, hid)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const second = "second@example.test"
	if err := NewService(d, Config{Members: []string{owner, second}}, clock.System{}, discard).Seed(ctx); err != nil {
		t.Fatal(err)
	}
	if read(second); locale != "ru" {
		t.Errorf("new member = %s", locale)
	}
	if read(owner); locale != "en" {
		t.Errorf("existing member changed to %s", locale)
	}
}

func TestContentLanguages(t *testing.T) {
	if got := DefaultContentLanguages([]string{"de", "xx"}, []string{"ru", "en", "nl-BE", "ru", "bad_tag"}); !slices.Equal(got,
		[]string{"de", "ru", "en", "nl"}) {
		t.Errorf("default = %v", got)
	}
	if got := DefaultContentLanguages(nil, nil); !slices.Equal(got, []string{"en"}) {
		t.Errorf("empty default = %v", got)
	}
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t) // created after the migration: on the default
	rec := &recorder{}
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	svc := NewService(d, Config{Members: []string{owner}}, clock.NewFake(now), discard, WithPublisher(rec))
	h, err := svc.Settings(ctx, hh.A)
	if err != nil || !slices.Equal(h.ContentLanguages, []string{"de", "ru", "en"}) {
		t.Fatalf("default = %v (%v)", h.ContentLanguages, err)
	}
	// A member changing their language may change the default: the household's settings changed,
	// and the cached ones are dropped.
	uk := "uk"
	wide := i18n.NewRegistry(i18n.Config{})
	if _, err := wide.Register("test", i18n.Interface, i18n.Messages{"a": {i18n.EN: "a", i18n.RU: "а", "uk": "а"}}); err != nil {
		t.Fatal(err)
	}
	svc = NewService(d, Config{Members: []string{owner}, Locales: wide}, clock.NewFake(now), discard, WithPublisher(rec))
	if h, _ = svc.Settings(ctx, hh.A); !slices.Equal(h.ContentLanguages, []string{"de", "ru", "en"}) {
		t.Fatalf("cached = %v", h.ContentLanguages)
	}
	if _, err := svc.Update(ctx, hh.B, Patch{LocaleTag: &uk}); err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.A); !slices.Equal(h.ContentLanguages, []string{"de", "ru", "uk", "en"}) {
		t.Errorf("after B moved to uk = %v", h.ContentLanguages)
	}
	if !slices.Equal(rec.payloads, []string{`{"settings":"changed"}`}) || rec.kinds[0] != port.KindHouseholdUpdated {
		t.Errorf("events = %v %v", rec.kinds, rec.payloads)
	}
	// Setting the default it reads is no change: the household stays on the default.
	rec.kinds, rec.payloads = nil, nil
	if _, err := svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{ContentLanguages: &[]string{"de", "ru", "uk", "en"}}); err != nil {
		t.Fatal(err)
	}
	if st := storedOf(t, d, hh.ID); st.contentLanguages != nil || len(rec.kinds) != 0 {
		t.Fatalf("no change stored %v, events %v", st.contentLanguages, rec.kinds)
	}
	// Either member sets them: canonical, each once, in the given order.
	me, err := svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{ContentLanguages: &[]string{"RU", "de", "ru", "uk"}})
	if err != nil || !slices.Equal(me.Household.Settings.ContentLanguages, []string{"ru", "de", "uk"}) {
		t.Fatalf("set = %v (%v)", me.Household.Settings.ContentLanguages, err)
	}
	if !slices.Equal(rec.payloads, []string{`{"settings":"changed"}`}) {
		t.Errorf("events = %v", rec.payloads)
	}
	if h, _ = svc.Settings(ctx, hh.A); !slices.Equal(h.ContentLanguages, []string{"ru", "de", "uk"}) {
		t.Errorf("A reads %v", h.ContentLanguages)
	}
	// The cache hands out copies.
	h.ContentLanguages[0] = "xx"
	if h, _ = svc.Settings(ctx, hh.A); h.ContentLanguages[0] != "ru" {
		t.Errorf("cache shared its slice: %v", h.ContentLanguages)
	}
	// Set languages stay when a member's language moves (no event).
	rec.kinds, rec.payloads = nil, nil
	ru := "ru"
	if _, err := svc.Update(ctx, hh.B, Patch{LocaleTag: &ru}); err != nil || len(rec.kinds) != 0 {
		t.Errorf("locale with set languages: %v %v", err, rec.kinds)
	}
	for name, langs := range map[string][]string{
		"empty":      {},
		"a country":  {"de-AT"},
		"not one":    {"zz"},
		"too many":   strings.Split("aa ab af ak am ar as az be bg bn bo br bs ca cs cy", " "),
		"blank item": {"de", ""},
	} {
		if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{ContentLanguages: &langs}); !strings.HasPrefix(validationField(err), "content_languages: ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if st := storedOf(t, d, hh.ID); !slices.Equal(st.contentLanguages, []string{"ru", "de", "uk"}) {
		t.Errorf("after the refusals: %v", st.contentLanguages)
	}
}
