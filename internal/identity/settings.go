package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/currency"
	"golang.org/x/text/language"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Household settings (ADR 0004 §4): where a household lives. The columns of
// 20270204000000_identity_household_settings.sql start empty; FillSettings writes the
// installation's Defaults into them at every start, and a household whose settings are still
// empty reads the Defaults (Service.Settings, GetMe). Only a member with the owner role changes
// them (UpdateHousehold).

// Defaults are the installation's household settings: what FillSettings writes into a household's
// empty settings, and what a household reads while they are empty.
type Defaults struct {
	// Country is an ISO 3166-1 alpha-2 code.
	Country string
	// Region is an ISO 3166-2 code within Country, or Country itself.
	Region string
	// Timezone is an IANA zone.
	Timezone string
	// Currency is an ISO 4217 code.
	Currency string
	// Locale is the installation's language: a household's default language.
	Locale string
	// PostalCode goes into the address when a household's settings are filled the first time
	// (SHIPMENTS_RECIPIENT_PLZ); "" for none.
	PostalCode string
}

// FallbackDefaults are the settings of an installation that configures none: Germany and Berlin,
// whose calendar the deadline code implements (ADR 0005), Europe/Berlin (HOUSEHOLD_TZ's default),
// EUR and the default UI language. Every installation from before country packs is German by
// construction (ADR 0004 §4), so an existing household with an empty country counts as DE.
func FallbackDefaults() Defaults {
	return Defaults{Country: "DE", Region: "DE-BE", Timezone: "Europe/Berlin", Currency: "EUR", Locale: string(DefaultLocale)}
}

// orFallback is d with FallbackDefaults' country and zone where d has none (a Service configured
// without Defaults, as some tests are): what a household stores when it is created.
func (d Defaults) orFallback() Defaults {
	fb := FallbackDefaults()
	if d.Country == "" {
		d.Country = fb.Country
	}
	if d.Timezone == "" {
		d.Timezone = fb.Timezone
	}
	return d
}

// LoadDefaults reads the installation's household settings over FallbackDefaults:
// HOUSEHOLD_COUNTRY and HOUSEHOLD_REGION (either may be given alone: a region names its country,
// and another country than DE without a region is its own region), HOUSEHOLD_TZ, and the postal
// code SHIPMENTS_RECIPIENT_PLZ (old name SHIPMENTS_DHL_RECIPIENT_PLZ). A value that is not a
// country, region or zone stops the start with its name.
func LoadDefaults(getenv func(string) string) (Defaults, error) {
	d := FallbackDefaults()
	country := strings.ToUpper(strings.TrimSpace(getenv("HOUSEHOLD_COUNTRY")))
	region := strings.ToUpper(strings.TrimSpace(getenv("HOUSEHOLD_REGION")))
	if country == "" && region != "" {
		if msg := checkRegionCode(region); msg != "" {
			return Defaults{}, fmt.Errorf("HOUSEHOLD_REGION: %s", msg)
		}
		country = region[:2]
	}
	if country != "" {
		if msg := checkCountry(country); msg != "" {
			return Defaults{}, fmt.Errorf("HOUSEHOLD_COUNTRY: %s", msg)
		}
		if country != d.Country {
			d.Region = country
		}
		d.Country = country
	}
	if region != "" {
		if msg := checkRegion(d.Country, region); msg != "" {
			return Defaults{}, fmt.Errorf("HOUSEHOLD_REGION: %s", msg)
		}
		d.Region = region
	}
	if tz := strings.TrimSpace(getenv("HOUSEHOLD_TZ")); tz != "" {
		if msg := checkTimezone(tz); msg != "" {
			return Defaults{}, fmt.Errorf("HOUSEHOLD_TZ: %s", msg)
		}
		d.Timezone = tz
	}
	plz := strings.TrimSpace(getenv("SHIPMENTS_RECIPIENT_PLZ"))
	if plz == "" {
		plz = strings.TrimSpace(getenv("SHIPMENTS_DHL_RECIPIENT_PLZ"))
	}
	if plz != "" {
		if !postalCodeRe.MatchString(plz) {
			return Defaults{}, errors.New("SHIPMENTS_RECIPIENT_PLZ: must be a postal code")
		}
		d.PostalCode = plz
	}
	return d, nil
}

// withFallback fills the fields d leaves empty from FallbackDefaults (a Config built by hand).
func (d Defaults) withFallback() Defaults {
	f := FallbackDefaults()
	if d.Country == "" {
		d.Country = f.Country
	}
	if d.Region == "" {
		d.Region = f.Region
		if d.Country != f.Country {
			d.Region = d.Country
		}
	}
	if d.Timezone == "" {
		d.Timezone = f.Timezone
	}
	if d.Currency == "" {
		d.Currency = f.Currency
	}
	if d.Locale == "" {
		d.Locale = f.Locale
	}
	return d
}

// region is the default region of a household in country: the installation's for its country,
// else the country itself.
func (d Defaults) region(country string) string {
	if country == d.Country {
		return d.Region
	}
	return country
}

var (
	countryRe    = regexp.MustCompile(`^[A-Z]{2}$`)
	regionRe     = regexp.MustCompile(`^[A-Z]{2}(-[A-Z0-9]{1,3})?$`)
	currencyRe   = regexp.MustCompile(`^[A-Z]{3}$`)
	postalCodeRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,15}$`)
)

// Bounds of the address fields, in runes.
const (
	maxStreet     = 200
	maxPostalCode = 16
	maxLocality   = 100
)

// checkCountry returns why c is not an ISO 3166-1 alpha-2 country code, "" when it is one.
func checkCountry(c string) string {
	if !countryRe.MatchString(c) {
		return "must be an ISO 3166-1 alpha-2 country code"
	}
	r, err := language.ParseRegion(c)
	if err != nil || !r.IsCountry() || r.Canonicalize().String() != c {
		return "is not a country code"
	}
	return ""
}

func checkRegionCode(r string) string {
	if !regionRe.MatchString(r) {
		return "must be an ISO 3166-2 code (DE-BE) or a country code"
	}
	return ""
}

// checkRegion returns why r is not a region of country, "" when it can be one: an ISO 3166-2 code
// with the country's prefix, or the country code itself. Which subdivisions exist is the region
// registry's (ADR 0005), not checked here.
func checkRegion(country, r string) string {
	if msg := checkRegionCode(r); msg != "" {
		return msg
	}
	if r[:2] != country {
		return fmt.Sprintf("must be in the household's country (%s or %s-…)", country, country)
	}
	return ""
}

func checkTimezone(tz string) string {
	if n := len(tz); n < 1 || n > 64 || tz == "Local" {
		return "must be an IANA time zone"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return "must be an IANA time zone"
	}
	return ""
}

func checkCurrency(c string) string {
	if !currencyRe.MatchString(c) {
		return "must be an ISO 4217 currency code"
	}
	if u, err := currency.ParseISO(c); err != nil || u == currency.XXX || u.String() != c {
		return "is not a currency code"
	}
	return ""
}

// cleanAddress trims a's fields and checks their length and form.
func cleanAddress(a port.Address) (port.Address, []FieldError) {
	var fields []FieldError
	field := func(name, v string, limit int) string {
		v = strings.TrimSpace(v)
		switch {
		case utf8.RuneCountInString(v) > limit:
			fields = append(fields, FieldError{Field: "address." + name, Message: fmt.Sprintf("must be at most %d characters", limit)})
		case strings.ContainsFunc(v, unicode.IsControl):
			fields = append(fields, FieldError{Field: "address." + name, Message: "must be one line of text"})
		}
		return v
	}
	out := port.Address{
		Street:     field("street", a.Street, maxStreet),
		PostalCode: field("postal_code", a.PostalCode, maxPostalCode),
		Locality:   field("locality", a.Locality, maxLocality),
	}
	if out.PostalCode != "" && !postalCodeRe.MatchString(out.PostalCode) &&
		!slices.ContainsFunc(fields, func(f FieldError) bool { return f.Field == "address.postal_code" }) {
		fields = append(fields, FieldError{Field: "address.postal_code", Message: "must be letters, digits, spaces and hyphens"})
	}
	return out, fields
}

// settingsPatch is the settings part of a HouseholdPatch, checked and normalised: nil = unchanged.
type settingsPatch struct {
	country, region, timezone, currency, locale *string
	address                                     *port.Address
}

func (p settingsPatch) empty() bool {
	return p.country == nil && p.region == nil && p.timezone == nil && p.currency == nil && p.locale == nil && p.address == nil
}

// cleanSettings checks the settings fields of p. Codes are upper-cased, everything trimmed; the
// default language is a locale the registry offers, in its canonical form.
func (s *Service) cleanSettings(p HouseholdPatch) (settingsPatch, []FieldError) {
	var out settingsPatch
	var fields []FieldError
	norm := func(v *string, upper bool) *string {
		if v == nil {
			return nil
		}
		s := strings.TrimSpace(*v)
		if upper {
			s = strings.ToUpper(s)
		}
		return &s
	}
	if out.country = norm(p.Country, true); out.country != nil {
		if msg := checkCountry(*out.country); msg != "" {
			fields = append(fields, FieldError{Field: "country", Message: msg})
		}
	}
	if out.region = norm(p.Region, true); out.region != nil {
		if msg := checkRegionCode(*out.region); msg != "" {
			fields = append(fields, FieldError{Field: "region", Message: msg})
		}
	}
	if out.timezone = norm(p.Timezone, false); out.timezone != nil {
		if msg := checkTimezone(*out.timezone); msg != "" {
			fields = append(fields, FieldError{Field: "timezone", Message: msg})
		}
	}
	if out.currency = norm(p.Currency, true); out.currency != nil {
		if msg := checkCurrency(*out.currency); msg != "" {
			fields = append(fields, FieldError{Field: "currency", Message: msg})
		}
	}
	if out.locale = norm(p.LocaleDefault, false); out.locale != nil {
		if l, ok := s.offeredLocale(*out.locale); ok {
			out.locale = &l
		} else {
			fields = append(fields, FieldError{Field: "locale_default", Message: s.localeMessage()})
		}
	}
	if p.Address != nil {
		a, errs := cleanAddress(*p.Address)
		out.address = &a
		fields = append(fields, errs...)
	}
	return out, fields
}

// apply returns cur with p's fields and the names of the fields that differ from cur.
func (p settingsPatch) apply(cur port.Household) (port.Household, []string) {
	next := cur
	var changed []string
	set := func(name string, dst *string, v *string) {
		if v != nil && *v != *dst {
			*dst = *v
			changed = append(changed, name)
		}
	}
	set("country", &next.Country, p.country)
	set("region", &next.Region, p.region)
	set("timezone", &next.Timezone, p.timezone)
	set("currency", &next.Currency, p.currency)
	set("locale_default", &next.LocaleDefault, p.locale)
	if p.address != nil && *p.address != cur.Address {
		next.Address = *p.address
		changed = append(changed, "address")
	}
	return next, changed
}

// storedSettings are the settings columns as stored; nil = not filled yet (content languages: the
// default), and the household's members' locales, owner first.
type storedSettings struct {
	country, region, timezone, locale *string
	currency                          string
	address                           port.Address
	contentLanguages                  []string
	memberLocales                     []string
}

// settingsColumns read the settings of the households row h and its members' locales (the
// default content languages hold them).
const settingsColumns = `h.country, h.region, h.timezone, h.currency, h.locale_default, h.address, h.content_languages,
	(SELECT array_agg(m.locale ORDER BY m.role = 'owner' DESC, m.created_at, m.id) FROM users m WHERE m.household_id = h.id)`

// scanSettings reads a row into extra (its first columns) and st (the settingsColumns after
// them, in that order).
func scanSettings(row pgx.Row, st *storedSettings, extra ...any) error {
	var address []byte
	dest := append(extra, &st.country, &st.region, &st.timezone, &st.currency, &st.locale, &address,
		&st.contentLanguages, &st.memberLocales)
	if err := row.Scan(dest...); err != nil {
		return err
	}
	st.address = port.Address{}
	if len(address) > 0 {
		if err := json.Unmarshal(address, &st.address); err != nil {
			return fmt.Errorf("identity: households.address: %w", err)
		}
	}
	return nil
}

// readSettings reads the household's stored settings in tx (RLS: the caller's household only).
func readSettings(ctx context.Context, tx pgx.Tx, household uuid.UUID, forUpdate bool) (storedSettings, error) {
	q := `SELECT ` + settingsColumns + ` FROM households h WHERE h.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF h`
	}
	var st storedSettings
	err := scanSettings(tx.QueryRow(ctx, q, household), &st)
	if errors.Is(err, pgx.ErrNoRows) {
		return storedSettings{}, ErrNotFound
	}
	return st, err
}

// keepStoredZone returns h with the zone st stores when the write does not change it: effective
// reads a stored zone this binary's zone database cannot load (a newer release's could) as the
// default, and writing that default back would lose the household's own zone after a rollback.
func keepStoredZone(h port.Household, st storedSettings, changed bool) port.Household {
	if !changed && st.timezone != nil {
		h.Timezone = *st.timezone
	}
	return h
}

// writeSettings stores h's settings on its household row in tx. Keys of the address this release
// does not know (a newer one wrote them before a rollback) stay.
func writeSettings(ctx context.Context, tx pgx.Tx, h port.Household) error {
	address, err := json.Marshal(h.Address)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE households SET country = $2, region = $3, timezone = $4, currency = $5,
		locale_default = $6, address = (address - 'street' - 'postal_code' - 'locality') || $7::jsonb WHERE id = $1`,
		h.ID, h.Country, h.Region, h.Timezone, h.Currency, h.LocaleDefault, address)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// effective is the settings the household of sc reads: what st stores, the installation's
// defaults for what it does not, and the default content languages while none are set.
func (s *Service) effective(ctx context.Context, sc scope.Scope, st storedSettings) port.Household {
	d := s.cfg.Defaults
	h := port.Household{ID: sc.HouseholdID, Country: d.Country, Timezone: d.Timezone, Currency: st.currency,
		LocaleDefault: d.Locale, Address: st.address}
	if st.country != nil {
		h.Country = *st.country
	}
	h.Region = d.region(h.Country)
	if st.region != nil {
		h.Region = *st.region
	}
	if st.timezone != nil {
		h.Timezone = *st.timezone
	}
	if st.locale != nil {
		h.LocaleDefault = *st.locale
	}
	if h.Currency == "" {
		h.Currency = d.Currency
	}
	loc, err := time.LoadLocation(h.Timezone)
	if err != nil {
		// The column checks only the length; the service writes loadable zones only.
		h.Timezone, loc = d.Timezone, s.defaultLoc
	}
	h.Location = loc
	h.ContentLanguages = slices.Clone(st.contentLanguages)
	if h.ContentLanguages == nil {
		h.ContentLanguages = DefaultContentLanguages(s.units.Packs(ctx, sc), st.memberLocales)
	}
	return h
}

// MaxContentLanguages bounds a household's content languages (the column's CHECK).
const MaxContentLanguages = 16

// PackLanguages are the languages of each country pack, primary first, until the pack registry
// exists (K4, ADR 0004 Manifest.Languages): the German pack's records are German.
var PackLanguages = map[string][]string{"de": {"de"}}

// DefaultContentLanguages are the content languages of a household that has set none (ADR 0009
// §1): the languages of its packs, then its members' languages (owner first), then en; each once,
// at most MaxContentLanguages.
func DefaultContentLanguages(packs, memberLocales []string) []string {
	var out []string
	add := func(v string) {
		l, err := i18n.Parse(v)
		if err != nil {
			return
		}
		if lang := string(l.Language()); !slices.Contains(out, lang) && len(out) < MaxContentLanguages {
			out = append(out, lang)
		}
	}
	for _, p := range packs {
		for _, l := range PackLanguages[p] {
			add(l)
		}
	}
	for _, l := range memberLocales {
		add(l)
	}
	add(string(i18n.Reference))
	return out
}

// cleanContentLanguages checks content languages a member sets: 1 to MaxContentLanguages language
// codes without a country, canonical, each once (the first position kept).
func cleanContentLanguages(in []string) ([]string, []FieldError) {
	const field = "content_languages"
	if len(in) == 0 {
		return nil, []FieldError{{Field: field, Message: "must name at least one language"}}
	}
	out := make([]string, 0, len(in))
	for _, v := range in {
		l, err := i18n.ParseLanguage(v)
		if err != nil {
			return nil, []FieldError{{Field: field, Message: fmt.Sprintf("%q is not a language code (de, en, ru)", v)}}
		}
		if !slices.Contains(out, string(l)) {
			out = append(out, string(l))
		}
	}
	if len(out) > MaxContentLanguages {
		return nil, []FieldError{{Field: field, Message: fmt.Sprintf("must name at most %d languages", MaxContentLanguages)}}
	}
	return out, nil
}

// updateContentLanguages stores langs as the content languages of sc's household (its row locked
// in tx) and reports whether they differ from what it read: setting the default it reads is no
// change, so a household on the default stays on it.
func (s *Service) updateContentLanguages(ctx context.Context, tx pgx.Tx, sc scope.Scope, langs []string) (bool, error) {
	st, err := readSettings(ctx, tx, sc.HouseholdID, false)
	if err != nil {
		return false, err
	}
	if slices.Equal(s.effective(ctx, sc, st).ContentLanguages, langs) {
		return false, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE households SET content_languages = $2 WHERE id = $1`, sc.HouseholdID, langs)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, ErrNotFound
	}
	return true, nil
}

// Settings implements port.Settings: the household's settings, read in the caller's scope and
// cached per household for Config.SettingsTTL. UpdateHousehold drops the cached entry when it
// changes one; EventHandler does on identity.household_updated.
func (s *Service) Settings(ctx context.Context, sc scope.Scope) (port.Household, error) {
	if h, ok := s.cachedSettings(sc.HouseholdID); ok {
		return h, nil
	}
	gen := s.settingsGeneration()
	var h port.Household
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := readSettings(ctx, tx, sc.HouseholdID, false)
		if err != nil {
			return err
		}
		h = s.effective(ctx, sc, st)
		return nil
	})
	if err != nil {
		return port.Household{}, err
	}
	s.rememberSettings(gen, h)
	return h, nil
}

type cachedSettings struct {
	h       port.Household
	expires time.Time
}

func (s *Service) cachedSettings(id uuid.UUID) (port.Household, bool) {
	if s.cfg.SettingsTTL <= 0 {
		return port.Household{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.settings[id]
	if !ok || !s.clock.Now().Before(e.expires) {
		delete(s.settings, id)
		return port.Household{}, false
	}
	h := e.h
	h.ContentLanguages = slices.Clone(h.ContentLanguages) // the caller's own, the cache keeps its copy
	return h, true
}

func (s *Service) settingsGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settingsGen
}

// rememberSettings caches h unless a household's settings were dropped since gen was read: the
// read may have seen the row before that change committed.
func (s *Service) rememberSettings(gen uint64, h port.Household) {
	if s.cfg.SettingsTTL <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.settingsGen {
		return
	}
	h.ContentLanguages = slices.Clone(h.ContentLanguages) // the caller keeps its own
	s.settings[h.ID] = cachedSettings{h: h, expires: s.clock.Now().Add(s.cfg.SettingsTTL)}
}

// forgetSettings drops the cached settings of a household.
func (s *Service) forgetSettings(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.settingsGen++
	delete(s.settings, id)
}

// EventHandler drops a household's cached settings on identity.household_updated. UpdateHousehold
// already does in its own process; wired into the dispatcher, a change made by another process
// reaches this one with the dispatch instead of after the cache's lifetime.
func (s *Service) EventHandler() events.Handler { return settingsHandler{s} }

type settingsHandler struct{ s *Service }

func (settingsHandler) Name() string { return "identity.settings_cache" }

func (h settingsHandler) HandleEvent(_ context.Context, e events.Event) error {
	if e.Kind == port.KindHouseholdUpdated {
		h.s.forgetSettings(e.HouseholdID)
	}
	return nil
}

// FillSettings writes the installation's Defaults into the empty settings of every household
// (ADR 0004 §4, ADR 0011 §2), once per household and logged. It runs at every start, so a
// household an older release created after a rollback is filled at the next upgrade. Households
// are enumerated as the system role (ids only) and each is written in the scope of one of its
// members, the owner first: the households_update policy lets a member update their own
// household, so the system role needs no new grant. A household without members keeps its empty
// settings; reading them gives the defaults all the same.
//
// The postal code of Defaults goes into the address only when the household's country is still
// empty, i.e. at its first fill: an address the owner cleared later stays clear. Module.Start
// logs an error of the fill instead of failing the start.
func (s *Service) FillSettings(ctx context.Context) error {
	var targets []scope.Scope
	orphans := 0
	err := s.db.AsSystem(ctx, "identity: households with empty settings", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT h.id, u.id FROM households h
			LEFT JOIN LATERAL (SELECT id FROM users WHERE household_id = h.id
				ORDER BY role = 'owner' DESC, created_at, id LIMIT 1) u ON true
			WHERE h.country IS NULL OR h.region IS NULL OR h.timezone IS NULL OR h.locale_default IS NULL
			ORDER BY h.created_at, h.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var household uuid.UUID
			var member *uuid.UUID
			if err := rows.Scan(&household, &member); err != nil {
				return err
			}
			if member == nil {
				orphans++
				continue
			}
			targets = append(targets, scope.Scope{UserID: *member, HouseholdID: household})
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("identity: households with empty settings: %w", err)
	}
	if orphans > 0 {
		s.logger.WarnContext(ctx, "identity: households without members keep empty settings", "count", orphans)
	}
	var errs []error
	for _, sc := range targets {
		filled, err := s.fillHousehold(ctx, sc)
		if err != nil {
			errs = append(errs, fmt.Errorf("identity: fill the settings of household %s: %w", sc.HouseholdID, err))
			continue
		}
		if len(filled) > 0 {
			s.forgetSettings(sc.HouseholdID)
			s.logger.InfoContext(ctx, "identity: household settings filled", "household_id", sc.HouseholdID,
				"fields", strings.Join(filled, ","))
		}
	}
	return errors.Join(errs...)
}

// fillHousehold fills the empty settings of sc's household in sc and names the fields it wrote.
func (s *Service) fillHousehold(ctx context.Context, sc scope.Scope) ([]string, error) {
	d := s.cfg.Defaults
	var filled []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, err := readSettings(ctx, tx, sc.HouseholdID, true)
		if errors.Is(err, ErrNotFound) {
			return nil // gone since the enumeration
		}
		if err != nil {
			return err
		}
		h := s.effective(ctx, sc, st)
		if st.country == nil {
			filled = append(filled, "country")
			if d.PostalCode != "" && h.Address.PostalCode == "" {
				h.Address.PostalCode = d.PostalCode
				filled = append(filled, "address")
			}
		}
		if st.region == nil {
			filled = append(filled, "region")
		}
		if st.timezone == nil {
			filled = append(filled, "timezone")
		}
		if st.locale == nil {
			filled = append(filled, "locale_default")
		}
		if len(filled) == 0 {
			return nil
		}
		return writeSettings(ctx, tx, keepStoredZone(h, st, false))
	})
	return filled, err
}

// Units says which server modules and country packs are enabled for a household: GetMe's
// enabled_modules and packs (ADR 0001 §10, ADR 0004 §4). Optional modules (F4) and the pack
// registry (K4) replace BuiltUnits with the enabled set.
type Units interface {
	EnabledModules(ctx context.Context, sc scope.Scope) []string
	Packs(ctx context.Context, sc scope.Scope) []string
}

// DefaultPacks are every household's packs until the pack registry exists: the German code is
// the only country code there is.
var DefaultPacks = []string{"de"}

// BuiltUnits answers every module the server was built with and DefaultPacks. modules is called
// on every read, so the composition root may pass a func over a module set it builds after the
// identity service.
func BuiltUnits(modules func() []string) Units { return builtUnits{modules: modules} }

type builtUnits struct{ modules func() []string }

func (u builtUnits) EnabledModules(context.Context, scope.Scope) []string {
	if u.modules == nil {
		return []string{}
	}
	out := slices.Clone(u.modules())
	slices.Sort(out)
	return slices.Compact(out)
}

func (builtUnits) Packs(context.Context, scope.Scope) []string { return slices.Clone(DefaultPacks) }

// WithUnits sets what GetMe answers as the household's enabled modules and packs. Without it,
// no modules and DefaultPacks.
func WithUnits(u Units) Option { return func(s *Service) { s.units = u } }
