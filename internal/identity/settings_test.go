package identity

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"reflect"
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
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func env(kv ...string) func(string) string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	tests := []struct {
		name string
		env  func(string) string
		want Defaults
		err  string
	}{
		{"nothing configured: Germany, Berlin", env(), FallbackDefaults(), ""},
		{"zone and postal code", env("HOUSEHOLD_TZ", "Europe/Vienna", "SHIPMENTS_RECIPIENT_PLZ", " 12345 "),
			Defaults{Country: "DE", Region: "DE-BE", Timezone: "Europe/Vienna", Currency: "EUR", Locale: "en", PostalCode: "12345"}, ""},
		{"old postal code name", env("SHIPMENTS_DHL_RECIPIENT_PLZ", "12345"),
			Defaults{Country: "DE", Region: "DE-BE", Timezone: "Europe/Berlin", Currency: "EUR", Locale: "en", PostalCode: "12345"}, ""},
		{"another Land", env("HOUSEHOLD_REGION", "de-by"),
			Defaults{Country: "DE", Region: "DE-BY", Timezone: "Europe/Berlin", Currency: "EUR", Locale: "en"}, ""},
		{"another country is its own region", env("HOUSEHOLD_COUNTRY", "nl", "HOUSEHOLD_TZ", "Europe/Amsterdam"),
			Defaults{Country: "NL", Region: "NL", Timezone: "Europe/Amsterdam", Currency: "EUR", Locale: "en"}, ""},
		{"country and region", env("HOUSEHOLD_COUNTRY", "AT", "HOUSEHOLD_REGION", "AT-9"),
			Defaults{Country: "AT", Region: "AT-9", Timezone: "Europe/Berlin", Currency: "EUR", Locale: "en"}, ""},
		{"not a country", env("HOUSEHOLD_COUNTRY", "EU"), Defaults{}, "HOUSEHOLD_COUNTRY"},
		{"not a code", env("HOUSEHOLD_COUNTRY", "Germany"), Defaults{}, "HOUSEHOLD_COUNTRY"},
		{"region of another country", env("HOUSEHOLD_COUNTRY", "NL", "HOUSEHOLD_REGION", "DE-BE"), Defaults{}, "HOUSEHOLD_REGION"},
		{"not a region", env("HOUSEHOLD_REGION", "Berlin"), Defaults{}, "HOUSEHOLD_REGION"},
		{"not a zone", env("HOUSEHOLD_TZ", "Mars/Olympus"), Defaults{}, "HOUSEHOLD_TZ"},
		{"not a postal code", env("SHIPMENTS_RECIPIENT_PLZ", "12;45"), Defaults{}, "SHIPMENTS_RECIPIENT_PLZ"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadDefaults(tc.env)
			if tc.err != "" {
				if err == nil || !strings.HasPrefix(err.Error(), tc.err+":") {
					t.Fatalf("err = %v, want one naming %s", err, tc.err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %+v (%v), want %+v", got, err, tc.want)
			}
		})
	}
}

// storedOf reads the stored settings columns of a household as the superuser would see them:
// nil for an empty column.
func storedOf(t *testing.T, d *dbtest.DB, id uuid.UUID) storedSettings {
	t.Helper()
	var st storedSettings
	err := d.AsSystem(context.Background(), "test", func(tx pgx.Tx) error {
		return scanSettings(tx.QueryRow(context.Background(), `SELECT `+settingsColumns+` FROM households h WHERE h.id = $1`, id), &st)
	})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// sameSettings compares two settings by their values (a Location is loaded per read).
func sameSettings(a, b port.Household) bool {
	a.Location, b.Location = nil, nil
	return reflect.DeepEqual(a, b)
}

func settingsService(t *testing.T, d *dbtest.DB, c clock.Clock, defaults Defaults) *Service {
	t.Helper()
	catalog, err := events.NewCatalog((&Module{}).EventKinds()...)
	if err != nil {
		t.Fatal(err)
	}
	return NewService(d, Config{Members: []string{owner}, Defaults: defaults}, c, discard,
		WithPublisher(events.NewOutbox(catalog, nopInserter{}, c)))
}

func TestFillSettings(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // empty settings exist only before the contract
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	nl := d.SeedHousehold(t)
	var empty uuid.UUID
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		// One household the owner moved to the Netherlands already (a stored country, no region
		// yet), and one without members.
		if _, err := tx.Exec(ctx, `UPDATE households SET country = 'NL' WHERE id = $1`, nl.ID); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO households (name) VALUES ('nobody') RETURNING id`).Scan(&empty)
	})
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := LoadDefaults(env("HOUSEHOLD_TZ", "Europe/Vienna", "SHIPMENTS_RECIPIENT_PLZ", "12345"))
	if err != nil {
		t.Fatal(err)
	}
	svc := settingsService(t, d, clock.System{}, defaults)
	if err := svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}

	st := storedOf(t, d, hh.ID)
	if str(st.country) != "DE" || str(st.region) != "DE-BE" || str(st.timezone) != "Europe/Vienna" || st.currency != "EUR" ||
		str(st.locale) != "en" || st.address != (port.Address{PostalCode: "12345"}) {
		t.Errorf("existing household: %s %s %s %s %s %+v", str(st.country), str(st.region), str(st.timezone), st.currency,
			str(st.locale), st.address)
	}
	// The stored country stays; its region is the country itself; the postal code of the
	// installation is not this household's.
	st = storedOf(t, d, nl.ID)
	if str(st.country) != "NL" || str(st.region) != "NL" || str(st.timezone) != "Europe/Vienna" || !st.address.IsZero() {
		t.Errorf("NL household: %s %s %s %+v", str(st.country), str(st.region), str(st.timezone), st.address)
	}
	// Nobody can write the memberless household in their scope: it stays empty and reads the
	// defaults.
	if st = storedOf(t, d, empty); st.country != nil || st.timezone != nil {
		t.Errorf("memberless household filled: %s %s", str(st.country), str(st.timezone))
	}

	// The owner clears the address; the next start fills nothing again (the postal code only
	// goes in at the first fill) and changes no other household. A key a newer release wrote
	// into the address survives the change.
	err = d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET address = address || '{"care_of": "x"}' WHERE id = $1`, hh.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Address: &port.Address{}}); err != nil {
		t.Fatal(err)
	}
	var raw string
	err = d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT address::text FROM households WHERE id = $1`, hh.ID).Scan(&raw)
	})
	if err != nil || raw != `{"care_of": "x"}` {
		t.Fatalf("address after clearing = %s (%v)", raw, err)
	}
	if err := svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}
	if st = storedOf(t, d, hh.ID); !st.address.IsZero() || str(st.country) != "DE" {
		t.Errorf("second fill changed the household: %s %+v", str(st.country), st.address)
	}
	// The fill published nothing; the owner's address change did.
	if got := householdEvents(t, d, nl.A); len(got) != 0 {
		t.Errorf("fill published %v", got)
	}
	if got := householdEvents(t, d, hh.B); len(got) != 1 || got[0][port.PayloadSettings] != port.SettingsChanged {
		t.Errorf("events of the address change = %v", got)
	}
}

func TestSettingsReadsDefaultsUntilFilledAndCaches(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	c := clock.NewFake(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	svc := settingsService(t, d, c, Defaults{})

	// Not filled yet: the installation's defaults, never empty.
	h, err := svc.Settings(ctx, hh.B)
	if err != nil {
		t.Fatal(err)
	}
	if h.ID != hh.ID || h.Country != "DE" || h.Region != "DE-BE" || h.Timezone != "Europe/Berlin" || h.Currency != "EUR" ||
		h.LocaleDefault != "en" || h.Location == nil || h.Location.String() != "Europe/Berlin" {
		t.Fatalf("defaults = %+v", h)
	}

	// A change behind the service's back shows only after the cache's lifetime.
	err = d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET timezone = 'Europe/Vienna' WHERE id = $1`, hh.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.A); h.Timezone != "Europe/Berlin" {
		t.Fatalf("cached read = %s", h.Timezone)
	}
	c.Advance(DefaultSettingsTTL)
	if h, _ = svc.Settings(ctx, hh.A); h.Timezone != "Europe/Vienna" || h.Location.String() != "Europe/Vienna" {
		t.Fatalf("after the lifetime = %s", h.Timezone)
	}

	// The owner's change drops the cached entry at once.
	tz := "Europe/Amsterdam"
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Timezone: &tz}); err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.B); h.Timezone != tz {
		t.Fatalf("after the owner's change = %s", h.Timezone)
	}

	// identity.household_updated, dispatched from another process's change, drops it too.
	err = d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET currency = 'CHF' WHERE id = $1`, hh.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.B); h.Currency != "EUR" {
		t.Fatalf("cached currency = %s", h.Currency)
	}
	handler := svc.EventHandler()
	if err := handler.HandleEvent(ctx, events.Event{Kind: "mail.something", HouseholdID: hh.ID}); err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.B); h.Currency != "EUR" {
		t.Fatalf("another kind dropped the entry: %s", h.Currency)
	}
	if err := handler.HandleEvent(ctx, events.Event{Kind: port.KindHouseholdUpdated, HouseholdID: hh.ID}); err != nil {
		t.Fatal(err)
	}
	if h, _ = svc.Settings(ctx, hh.B); h.Currency != "CHF" {
		t.Fatalf("after the event = %s", h.Currency)
	}

	// The cache is per household: another household reads its own.
	other := d.SeedHousehold(t)
	if h, _ = svc.Settings(ctx, other.A); h.ID != other.ID || h.Currency != "EUR" || h.Timezone != "Europe/Berlin" {
		t.Fatalf("other household = %+v", h)
	}
}

func TestUpdateHouseholdSettingsAreTheOwners(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	other := d.SeedHousehold(t)
	svc := settingsService(t, d, clock.NewFake(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)), Defaults{})
	if err := svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}
	s := func(v string) *string { return &v }

	// The owner (A) moves the household to Bavaria, sets the address and the default language.
	me, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Region: s("de-by"), LocaleDefault: s("ru"),
		Address: &port.Address{Street: " Musterweg 1 ", PostalCode: "12345", Locality: "Musterstadt"}})
	if err != nil {
		t.Fatal(err)
	}
	got := me.Household.Settings
	if got.Country != "DE" || got.Region != "DE-BY" || got.LocaleDefault != "ru" ||
		got.Address != (port.Address{Street: "Musterweg 1", PostalCode: "12345", Locality: "Musterstadt"}) {
		t.Fatalf("after the owner's change: %+v", got)
	}
	// The spouse (B, member) sees it ...
	if me, err = svc.Me(ctx, hh.B); err != nil || me.Household.Settings.Region != "DE-BY" {
		t.Fatalf("spouse sees %+v (%v)", me.Household.Settings, err)
	}
	// ... may send the current values and move the history start ...
	start := date(2024, time.June, 1)
	if _, err := svc.UpdateHousehold(ctx, hh.B, HouseholdPatch{HistoryStart: &start, Region: s("DE-BY"), Currency: s("EUR")}); err != nil {
		t.Fatalf("spouse, no settings change: %v", err)
	}
	// ... but changes none of the owner's settings, and the refused request changes nothing at all.
	later := date(2025, time.March, 1)
	for name, p := range map[string]HouseholdPatch{
		"country":  {Country: s("NL"), Region: s("NL")},
		"zone":     {Timezone: s("Europe/Vienna")},
		"currency": {Currency: s("CHF"), HistoryStart: &later},
		"language": {LocaleDefault: s("en")},
		"address":  {Address: &port.Address{}},
	} {
		if _, err := svc.UpdateHousehold(ctx, hh.B, p); !errors.Is(err, ErrOwnerOnly) {
			t.Errorf("spouse changes %s: %v", name, err)
		}
	}
	if me, _ = svc.Me(ctx, hh.A); !sameSettings(me.Household.Settings, got) || !me.Household.HistoryStart.Equal(start) {
		t.Errorf("refused changes left a trace: %+v %v", me.Household.Settings, me.Household.HistoryStart)
	}

	// Moving to another country needs a region in it.
	var verr *ValidationError
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Country: s("NL")}); !errors.As(err, &verr) || verr.Fields[0].Field != "region" {
		t.Fatalf("country without its region: %v", err)
	}
	me, err = svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Country: s("NL"), Region: s("NL"), Timezone: s("Europe/Amsterdam")})
	if err != nil || me.Household.Settings.Country != "NL" || me.Household.Settings.Region != "NL" ||
		me.Household.Settings.Location.String() != "Europe/Amsterdam" {
		t.Fatalf("to NL: %+v (%v)", me.Household.Settings, err)
	}

	// Invalid values name their fields; nothing is written.
	_, err = svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Country: s("EU"), Region: s("Berlin"), Timezone: s("Local"),
		Currency: s("ABC"), LocaleDefault: s("nl"), Address: &port.Address{Street: strings.Repeat("x", maxStreet+1),
			PostalCode: "12;45", Locality: "a\nb"}})
	if !errors.As(err, &verr) {
		t.Fatalf("invalid values: %v", err)
	}
	var names []string
	for _, f := range verr.Fields {
		names = append(names, f.Field)
	}
	slices.Sort(names)
	want := []string{"address.locality", "address.postal_code", "address.street", "country", "currency", "locale_default", "region", "timezone"}
	if !slices.Equal(names, want) {
		t.Errorf("invalid fields = %v, want %v", names, want)
	}

	// Every change published identity.household_updated for both members; the other household
	// saw nothing and kept its settings.
	var kinds []string
	for _, p := range householdEvents(t, d, hh.B) {
		kinds = append(kinds, p[port.PayloadHistoryStart]+"/"+p[port.PayloadSettings])
	}
	if !slices.Equal(kinds, []string{"/changed", "earlier/", "/changed"}) {
		t.Errorf("events = %v", kinds)
	}
	if ev := householdEvents(t, d, other.A); len(ev) != 0 {
		t.Errorf("other household sees %v", ev)
	}
	if h, _ := svc.Settings(ctx, other.A); h.Country != "DE" || h.Region != "DE-BE" {
		t.Errorf("other household = %+v", h)
	}
	// A forged scope (this owner, the other household) finds nothing to change.
	forged := scope.Scope{UserID: hh.A.UserID, HouseholdID: other.ID}
	if _, err := svc.UpdateHousehold(ctx, forged, HouseholdPatch{Country: s("AT"), Region: s("AT")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("forged scope: %v", err)
	}
}

func TestMeListsUnits(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	built := []string{"tax", "identity", "finance", "tax"}
	svc := NewService(d, Config{Members: []string{owner}}, clock.System{}, discard,
		WithUnits(BuiltUnits(func() []string { return built })))
	me, err := svc.Me(ctx, hh.B)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(me.EnabledModules, []string{"finance", "identity", "tax"}) || !slices.Equal(me.Packs, []string{"de"}) {
		t.Fatalf("units = %v %v", me.EnabledModules, me.Packs)
	}
	// Without units wired: no modules, the German pack.
	me, err = NewService(d, Config{Members: []string{owner}}, clock.System{}, discard).Me(ctx, hh.A)
	if err != nil || len(me.EnabledModules) != 0 || me.EnabledModules == nil || !slices.Equal(me.Packs, DefaultPacks) {
		t.Fatalf("unwired units = %#v %v (%v)", me.EnabledModules, me.Packs, err)
	}
}

// upgradeDB runs a service on a database without dbtest's pools: scoped transactions as the app
// role (RLS applies), the system role's as the superuser (which bypasses RLS as it does).
type upgradeDB struct{ app, super *pgx.Conn }

func (u upgradeDB) InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, u.app, func(tx pgx.Tx) error {
		if err := db.SetScope(ctx, tx, s); err != nil {
			return err
		}
		return fn(tx)
	})
}

func (u upgradeDB) AsSystem(ctx context.Context, _ string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, u.super, fn)
}

// TestHouseholdSettingsUpgrade is the upgrade of a deployed database: every migration but the
// settings one, a household with its two members as the previous release has them, then the
// migration (columns empty, no data written in SQL), the start's fill in a member's scope
// (DE / DE-BE / the configured zone / EUR), and the Down section.
func TestHouseholdSettingsUpgrade(t *testing.T) {
	e := dbtest.NewUnmigrated(t)
	ctx := context.Background()
	const file = "20270204000000_identity_household_settings.sql"
	before := fstest.MapFS{}
	err := fs.WalkDir(migrations.FS, ".", func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() || p == file || isContract(p) {
			return err
		}
		b, err := fs.ReadFile(migrations.FS, p)
		before[p] = &fstest.MapFile{Data: b}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Stat(migrations.FS, file); err != nil || len(before) == 0 {
		t.Fatalf("migration file set is wrong: %v", err)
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
		id    uuid.UUID
		email string
		role  string
	}{{memberID, "member@example.test", "member"}, {ownerID, "owner@example.test", "owner"}} {
		if _, err := conn.Exec(ctx, `INSERT INTO users (id, household_id, email, role) VALUES ($1, $2, $3, $4)`,
			u.id, hid, u.email, u.role); err != nil {
			t.Fatal(err)
		}
	}

	if err := db.Migrate(ctx, e.OwnerDSN, preContract(t), discard); err != nil {
		t.Fatal(err)
	}
	var country, region, timezone, locale *string
	var currency, address string
	read := func() {
		t.Helper()
		if err := conn.QueryRow(ctx, `SELECT country, region, timezone, currency, locale_default, address::text
			FROM households WHERE id = $1`, hid).Scan(&country, &region, &timezone, &currency, &locale, &address); err != nil {
			t.Fatal(err)
		}
	}
	read()
	if country != nil || region != nil || timezone != nil || locale != nil || currency != "EUR" || address != "{}" {
		t.Fatalf("after the migration: %s %s %s %s %s %s", str(country), str(region), str(timezone), currency, str(locale), address)
	}

	app, err := pgx.Connect(ctx, e.AppDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close(ctx)
	defaults, err := LoadDefaults(env("HOUSEHOLD_TZ", "Europe/Berlin"))
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(upgradeDB{app: app, super: conn}, Config{Members: []string{"owner@example.test"}, Defaults: defaults},
		clock.System{}, discard)
	if err := svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}
	read()
	if str(country) != "DE" || str(region) != "DE-BE" || str(timezone) != "Europe/Berlin" || currency != "EUR" ||
		str(locale) != "en" || address != "{}" {
		t.Fatalf("after the fill: %s %s %s %s %s %s", str(country), str(region), str(timezone), currency, str(locale), address)
	}
	// The owner reads them through GetMe as the previous release's columns stayed as they were.
	me, err := svc.Me(ctx, scope.Scope{UserID: ownerID, HouseholdID: hid})
	if err != nil || me.Household.Settings.Region != "DE-BE" || !me.Household.HistoryStart.Equal(port.DefaultHistoryStart) {
		t.Fatalf("me = %+v (%v)", me.Household, err)
	}

	// The Down section removes the columns again.
	if _, err := conn.Exec(ctx, migrationSection(t, file, "-- +goose Down")); err != nil {
		t.Fatalf("down: %v", err)
	}
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name = 'households'
		AND column_name IN ('country', 'region', 'timezone', 'currency', 'locale_default', 'address')`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("columns after down: %d %v", n, err)
	}
}

// failingFill fails the fill's enumeration and passes everything else to DB.
type failingFill struct{ DB }

func (f failingFill) AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error {
	if reason == "identity: households with empty settings" {
		return errors.New("connection reset")
	}
	return f.DB.AsSystem(ctx, reason, fn)
}

// A failed fill is logged and the start goes on: the household reads the defaults it would have
// been given, and the next start fills it.
func TestStartGoesOnWhenTheFillFails(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // empty settings exist only before the contract
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	var logs strings.Builder
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	svc := NewService(failingFill{d}, Config{Members: []string{owner}}, clock.System{}, logger)
	if err := NewModule(svc, logger).Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	if !strings.Contains(logs.String(), "household settings not filled") || !strings.Contains(logs.String(), "connection reset") {
		t.Errorf("logs = %s", logs.String())
	}
	if st := storedOf(t, d, hh.ID); st.country != nil {
		t.Errorf("filled although the fill failed: %s", str(st.country))
	}
	if h, err := svc.Settings(ctx, hh.A); err != nil || h.Country != "DE" || h.Region != "DE-BE" {
		t.Errorf("settings = %+v (%v)", h, err)
	}
	// Seeding still stops the start.
	if err := NewModule(NewService(failingFill{d}, Config{}, clock.System{}, logger), logger).Start(ctx); err == nil {
		t.Error("start without members succeeded")
	}
}

// A zone this binary cannot load (a newer release's zone database knew it) reads as the default
// but stays stored through the fill and through changes of other settings.
func TestStoredZoneSurvivesWrites(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	hh := d.SeedHousehold(t)
	err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET country = 'DE', timezone = 'Mars/Olympus' WHERE id = $1`, hh.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := settingsService(t, d, clock.System{}, Defaults{})
	if err := svc.FillSettings(ctx); err != nil {
		t.Fatal(err)
	}
	st := storedOf(t, d, hh.ID)
	if str(st.timezone) != "Mars/Olympus" || str(st.region) != "DE-BE" || str(st.locale) != "en" {
		t.Fatalf("after the fill: %s %s %s", str(st.timezone), str(st.region), str(st.locale))
	}
	if h, _ := svc.Settings(ctx, hh.A); h.Timezone != "Europe/Berlin" || h.Location.String() != "Europe/Berlin" {
		t.Fatalf("read = %s", h.Timezone)
	}
	region := "DE-BY"
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Region: &region}); err != nil {
		t.Fatal(err)
	}
	if st = storedOf(t, d, hh.ID); str(st.timezone) != "Mars/Olympus" || str(st.region) != "DE-BY" {
		t.Fatalf("after a region change: %s %s", str(st.timezone), str(st.region))
	}
	// The owner's own choice of a zone replaces it.
	tz := "Europe/Vienna"
	if _, err := svc.UpdateHousehold(ctx, hh.A, HouseholdPatch{Timezone: &tz}); err != nil {
		t.Fatal(err)
	}
	if st = storedOf(t, d, hh.ID); str(st.timezone) != tz {
		t.Fatalf("after a zone change: %s", str(st.timezone))
	}
}
