package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is what the service needs: scoped transactions for the profile, the system role for seeding
// and first-login binding, which by definition happen before a scope exists.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Locale is a UI language (§9.8): a BCP 47 tag the locale registry offers (ADR 0009 §1,
// i18n.Registry.Locales). The service checks it against its own registry (Config.Locales); the
// methods below use the process's (i18n.Default).
type Locale string

const (
	LocaleRU Locale = "ru"
	LocaleEN Locale = "en"
)

// DefaultLocale is the language of a member who has not chosen one (the users.locale default) and
// the fallback for any value that is not a supported locale.
const DefaultLocale = LocaleEN

// Valid reports whether the process's locale registry offers l (en and ru in every build).
func (l Locale) Valid() bool { return i18n.Default().Supports(i18n.Locale(l)) }

// ParseLocale returns s as a supported locale, DefaultLocale for anything else (empty included).
func ParseLocale(s string) Locale {
	if l := Locale(s); l.Valid() {
		return l
	}
	return DefaultLocale
}

// legacyLocales are the values of the deprecated Locale enum (Me.locale, users.locale before ADR
// 0009).
var legacyLocales = []i18n.Locale{i18n.EN, i18n.RU}

// legacyLocale is the first locale of chain that the deprecated enum has, en when none.
func legacyLocale(chain []i18n.Locale) Locale {
	for _, l := range chain {
		if slices.Contains(legacyLocales, l) {
			return Locale(l)
		}
	}
	return DefaultLocale
}

// Role of a member in the household.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

// Member is a household member as other members see them.
type Member struct {
	ID          uuid.UUID
	Email       string
	DisplayName string
	Role        Role
}

// Household is the signed-in user's household.
type Household struct {
	ID      uuid.UUID
	Name    string
	Members []Member
	// HistoryStart is the "load data since" date (00:00 UTC): mail and bank imports skip
	// anything older. Either member may change it.
	HistoryStart time.Time
	// Settings say where the household lives (settings.go); only the owner role changes them.
	Settings port.Household
	// Persons are everybody the household's records talk about, the members' persons first (member
	// order), and Relationships the dated facts between them (persons.go, ADR 0008 §1).
	Persons       []port.Person
	Relationships []port.Relationship
}

// Me is the signed-in user.
type Me struct {
	ID          uuid.UUID
	Email       string
	DisplayName string
	// Locale is LocaleTag as the deprecated enum has it: en or ru, the first of its chain.
	Locale Locale
	// LocaleTag is the user's UI language (ADR 0009 §1): their own when the registry offers it,
	// else the first offered of its language, the household's locale_default and en.
	LocaleTag i18n.Locale
	Role      Role
	Household Household
	// LLMFallbackPrivate is the user's §9.3 opt-in for the fallback LLM on private content.
	LLMFallbackPrivate bool
	// EnabledModules and Packs are the household's enabled server modules and country packs
	// (Units).
	EnabledModules []string
	Packs          []string
}

// Patch changes the user's own profile; nil fields stay. Locale and LocaleTag must be a locale the
// registry offers; given together (the deprecated enum and the tag), they must be the same.
type Patch struct {
	Locale             *Locale
	LocaleTag          *string
	DisplayName        *string
	LLMFallbackPrivate *bool
}

// HouseholdPatch changes settings of the caller's household; nil fields stay. Either member may
// move HistoryStart, set ContentLanguages and confirm relationships; the other fields are the owner
// role's (ErrOwnerOnly).
type HouseholdPatch struct {
	HistoryStart *time.Time
	// ConfirmRelationships confirms relationships of the household (at most MaxConfirmations), the
	// migrated marriage of a household of two above all (persons.go).
	ConfirmRelationships []RelationshipConfirmation
	// ContentLanguages replaces the household's content languages (1 to MaxContentLanguages
	// language codes); see port.Household.ContentLanguages.
	ContentLanguages *[]string
	Country          *string
	Region           *string
	Timezone         *string
	Currency         *string
	LocaleDefault    *string
	// Address replaces the whole address.
	Address *port.Address
}

// MinHistoryStart is the earliest accepted "load data since" date (the column's CHECK).
var MinHistoryStart = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

// FieldError names one invalid input field.
type FieldError struct {
	Field   string
	Message string
}

// ValidationError lists invalid fields of a Patch.
type ValidationError struct{ Fields []FieldError }

func (e *ValidationError) Error() string {
	names := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		names[i] = f.Field
	}
	return "identity: invalid " + strings.Join(names, ", ")
}

// ErrNotFound means the scoped user row is not visible (deleted user with a live session).
var ErrNotFound = errors.New("identity: user not found")

// ErrOwnerOnly means a member without the owner role tried to change a household setting that
// is the owner's (country, region, time zone, currency, default language, address).
var ErrOwnerOnly = errors.New("identity: only the household's owner changes this setting")

// MaxDisplayName bounds display names in runes.
const MaxDisplayName = 100

// Config configures the service.
type Config struct {
	// Members are the lower-cased emails from HOUSEHOLD_MEMBERS; the first one is the owner.
	Members []string
	// HouseholdName is used when the household is created.
	HouseholdName string
	// CacheTTL bounds how long a sub -> scope binding is reused without a database round trip.
	// The system pool is tiny (§9.1) and every request (SSE included) resolves the user.
	CacheTTL time.Duration
	// Defaults are the installation's household settings (LoadDefaults); fields left empty come
	// from FallbackDefaults.
	Defaults Defaults
	// SettingsTTL bounds how long Settings reuses a household's settings: 0 is
	// DefaultSettingsTTL, a negative value turns the cache off.
	SettingsTTL time.Duration
	// Locales is the locale registry a user's and a household's language are checked against; nil
	// is i18n.Default().
	Locales *i18n.Registry
}

// DefaultSettingsTTL is how long Settings reuses a household's settings, as the subject cache of
// the composition root.
const DefaultSettingsTTL = 30 * time.Second

// Service implements household seeding, httpx.UserResolver, the profile and household use cases,
// port.HistoryStart and port.Settings.
type Service struct {
	db         DB
	cfg        Config
	clock      clock.Clock
	logger     *slog.Logger
	pub        events.Publisher
	units      Units
	defaultLoc *time.Location

	mu          sync.Mutex
	cache       map[string]cachedScope
	settings    map[uuid.UUID]cachedSettings
	settingsGen uint64
	// planner is the decision engine invites and relationship changes ask (UsePlanner); nil until the
	// composition root connects it.
	planner func() Planner
	// setup is the first-run setup of a fresh installation (WithSetup, setup.go); the zero value offers none.
	setup SetupConfig
}

type cachedScope struct {
	scope   scope.Scope
	expires time.Time
}

var (
	_ httpx.UserResolver = (*Service)(nil)
	_ httpx.DemoMembers  = (*Service)(nil)
	_ port.HistoryStart  = (*Service)(nil)
	_ port.Settings      = (*Service)(nil)
)

// Option configures the service.
type Option func(*Service)

// WithPublisher publishes identity.household_updated when a household setting changes. Without it
// nothing is published (tests of the profile use cases).
func WithPublisher(p events.Publisher) Option { return func(s *Service) { s.pub = p } }

// NewService builds the service.
func NewService(db DB, cfg Config, c clock.Clock, logger *slog.Logger, opts ...Option) *Service {
	if cfg.HouseholdName == "" {
		cfg.HouseholdName = "Household"
	}
	members := make([]string, 0, len(cfg.Members))
	for _, m := range cfg.Members {
		if m = strings.ToLower(strings.TrimSpace(m)); m != "" {
			members = append(members, m)
		}
	}
	cfg.Members = members
	cfg.Defaults = cfg.Defaults.withFallback()
	if cfg.SettingsTTL == 0 {
		cfg.SettingsTTL = DefaultSettingsTTL
	}
	if cfg.Locales == nil {
		cfg.Locales = i18n.Default()
	}
	s := &Service{db: db, cfg: cfg, clock: c, logger: logger, cache: map[string]cachedScope{},
		settings: map[uuid.UUID]cachedSettings{}, units: BuiltUnits(nil)}
	var err error
	if s.defaultLoc, err = time.LoadLocation(cfg.Defaults.Timezone); err != nil {
		logger.Error("identity: the default household time zone does not load; using UTC", "timezone", cfg.Defaults.Timezone, "error", err)
		s.defaultLoc = time.UTC
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// seedLock serialises seeding across pods starting at once.
const seedLock = "lifeholder.identity.seed"

// Seed makes sure every configured member has a users row in the one household. It never deletes
// or rebinds anyone: removing an email from the config only stops future first-login binding.
func (s *Service) Seed(ctx context.Context) error {
	if len(s.cfg.Members) == 0 {
		return errors.New("identity: no household members configured")
	}
	return s.db.AsSystem(ctx, "identity: seed household members", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, seedLock); err != nil {
			return err
		}
		var household uuid.UUID
		err := tx.QueryRow(ctx, `SELECT household_id FROM users WHERE email = ANY($1) ORDER BY created_at LIMIT 1`, s.cfg.Members).Scan(&household)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id FROM households ORDER BY created_at LIMIT 1`).Scan(&household)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			// The first household of a fresh installation: its owner chooses the country pack in the
			// first-run setup when the installation offers one (setup.go); NULL asks nobody. Its country
			// and zone are NOT NULL from the contract release on (T10): it starts with the installation's
			// defaults, as FillSettings would write them at this start (the postal code with them), and
			// the setup's choice replaces them.
			d := s.cfg.Defaults.orFallback()
			address := "{}"
			if d.PostalCode != "" {
				b, err := json.Marshal(port.Address{PostalCode: d.PostalCode})
				if err != nil {
					return err
				}
				address = string(b)
			}
			err = tx.QueryRow(ctx, `INSERT INTO households (name, setup, country, timezone, address)
				VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING id`, s.cfg.HouseholdName,
				s.setup.seedState(), d.Country, d.Timezone, address).Scan(&household)
		}
		if err != nil {
			return fmt.Errorf("identity: household: %w", err)
		}
		// A new member starts in the household's default language (ADR 0009 §1: a member who has
		// not chosen one); existing members keep theirs.
		var householdLocale *string
		if err := tx.QueryRow(ctx, `SELECT locale_default FROM households WHERE id = $1`, household).Scan(&householdLocale); err != nil {
			return fmt.Errorf("identity: household language: %w", err)
		}
		def := s.cfg.Defaults.Locale
		if householdLocale != nil {
			def = *householdLocale
		}
		locale := string(s.cfg.Locales.Resolve(i18n.Locale(def)))
		for i, email := range s.cfg.Members {
			role := RoleMember
			if i == 0 {
				role = RoleOwner
			}
			if _, err := tx.Exec(ctx, `INSERT INTO users (household_id, email, role, locale) VALUES ($1, $2, $3, $4)
				ON CONFLICT (email) DO NOTHING`, household, email, string(role), locale); err != nil {
				return fmt.Errorf("identity: seed member %d: %w", i, err)
			}
		}
		return nil
	})
}

// ResolveUser implements httpx.UserResolver (§9.4): a known sub resolves to its user; an unknown
// sub binds to the seeded member with the same email only if the token says the email is verified,
// the email is still in HOUSEHOLD_MEMBERS and that member has no sub yet. A verified email that is
// not seeded is accepted into the household of its open invite (AcceptInvite, ADR 0008 §8). Everyone
// else is httpx.ErrUnknownUser — including a second account at the provider claiming an already
// bound email.
func (s *Service) ResolveUser(ctx context.Context, c httpx.Claims) (scope.Scope, error) {
	if c.Subject == "" {
		return scope.Scope{}, httpx.ErrUnknownUser
	}
	if sc, ok := s.cached(c.Subject); ok {
		return sc, nil
	}
	var sc scope.Scope
	var accepted *Invite
	email := strings.ToLower(strings.TrimSpace(c.Email))
	err := s.db.AsSystem(ctx, "identity: resolve subject", func(tx pgx.Tx) error {
		accepted = nil
		err := tx.QueryRow(ctx, `SELECT id, household_id FROM users WHERE oidc_sub = $1`, c.Subject).
			Scan(&sc.UserID, &sc.HouseholdID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if !c.EmailVerified || email == "" {
			return httpx.ErrUnknownUser
		}
		if !slices.Contains(s.cfg.Members, email) {
			var inv Invite
			var ok bool
			if sc, inv, ok, err = s.AcceptInvite(ctx, tx, c, email); err != nil || !ok {
				if err == nil {
					err = httpx.ErrUnknownUser
				}
				return err
			}
			if inv.ID != uuid.Nil {
				accepted = &inv
			}
			return nil
		}
		err = tx.QueryRow(ctx, `UPDATE users
			SET oidc_sub = $1, display_name = CASE WHEN display_name = '' THEN $3 ELSE display_name END
			WHERE email = $2 AND oidc_sub IS NULL
			RETURNING id, household_id`, c.Subject, email, truncateRunes(strings.TrimSpace(c.Name), MaxDisplayName)).
			Scan(&sc.UserID, &sc.HouseholdID)
		if errors.Is(err, pgx.ErrNoRows) {
			// A request of the same first page load may have bound this very sub a moment ago
			// (it held the row while this UPDATE waited, which then saw oidc_sub set): read
			// the binding again, now committed. Otherwise: not seeded, or bound to another sub,
			// both strangers.
			err = tx.QueryRow(ctx, `SELECT id, household_id FROM users WHERE oidc_sub = $1`, c.Subject).
				Scan(&sc.UserID, &sc.HouseholdID)
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.ErrUnknownUser
			}
			return err
		}
		if err == nil {
			s.logger.InfoContext(ctx, "identity: subject bound on first login", "user_id", sc.UserID)
		}
		return err
	})
	if err != nil {
		return scope.Scope{}, err
	}
	if accepted != nil {
		s.logger.InfoContext(ctx, "identity: invite accepted; subject bound on first login", "user_id", sc.UserID,
			"household_id", sc.HouseholdID, "invite_id", accepted.ID)
		s.joined(ctx, sc, *accepted, email)
	}
	s.remember(c.Subject, sc)
	return sc, nil
}

// DemoMembers implements httpx.DemoMembers for the demo sign-in (AUTH_MODE=demo): the configured
// members that have a users row, in HOUSEHOLD_MEMBERS order. It runs before anyone is signed in,
// so as the system role.
func (s *Service) DemoMembers(ctx context.Context) ([]httpx.DemoMember, error) {
	var out []httpx.DemoMember
	err := s.db.AsSystem(ctx, "identity: list the demo members", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, household_id, email, display_name FROM users WHERE email = ANY($1)
			ORDER BY array_position($1::text[], email)`, s.cfg.Members)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (httpx.DemoMember, error) {
			var m httpx.DemoMember
			err := r.Scan(&m.Scope.UserID, &m.Scope.HouseholdID, &m.Email, &m.Name)
			return m, err
		})
		return err
	})
	return out, err
}

// ResolveSubject maps an OIDC sub that is already bound to a member (the person signed in to the
// app once) to their scope. Unlike ResolveUser it never binds: an unknown sub is
// httpx.ErrUnknownUser. The MCP OAuth path (§9.70) uses it, so a token minted for the MCP client
// cannot be the one that makes someone a member.
func (s *Service) ResolveSubject(ctx context.Context, sub string) (scope.Scope, error) {
	if sub == "" {
		return scope.Scope{}, httpx.ErrUnknownUser
	}
	if sc, ok := s.cached(sub); ok {
		return sc, nil
	}
	var sc scope.Scope
	err := s.db.AsSystem(ctx, "identity: resolve bound subject", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT id, household_id FROM users WHERE oidc_sub = $1`, sub).
			Scan(&sc.UserID, &sc.HouseholdID)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return scope.Scope{}, httpx.ErrUnknownUser
	}
	if err != nil {
		return scope.Scope{}, err
	}
	s.remember(sub, sc)
	return sc, nil
}

func (s *Service) cached(sub string) (scope.Scope, bool) {
	if s.cfg.CacheTTL <= 0 {
		return scope.Scope{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.cache[sub]
	if !ok || !s.clock.Now().Before(e.expires) {
		delete(s.cache, sub)
		return scope.Scope{}, false
	}
	return e.scope, true
}

func (s *Service) remember(sub string, sc scope.Scope) {
	if s.cfg.CacheTTL <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cache[sub] = cachedScope{scope: sc, expires: s.clock.Now().Add(s.cfg.CacheTTL)}
}

// Me returns the signed-in user with their household and its members.
func (s *Service) Me(ctx context.Context, sc scope.Scope) (Me, error) {
	var me Me
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	return me, err
}

// Update changes the signed-in user's locale, display name and/or LLM fallback opt-in. A new
// locale of a member of a household whose content languages are the default (the members'
// languages are part of it) publishes identity.household_updated {settings: changed}.
func (s *Service) Update(ctx context.Context, sc scope.Scope, p Patch) (Me, error) {
	var name *string
	locale, fields := s.patchLocale(p)
	if p.DisplayName != nil {
		n := strings.TrimSpace(*p.DisplayName)
		if n == "" || utf8.RuneCountInString(n) > MaxDisplayName {
			fields = append(fields, FieldError{Field: "display_name", Message: fmt.Sprintf("must be 1 to %d characters", MaxDisplayName)})
		}
		name = &n
	}
	if len(fields) > 0 {
		return Me{}, &ValidationError{Fields: fields}
	}
	var me Me
	languagesMoved := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var old string
		var derived bool
		err := tx.QueryRow(ctx, `SELECT u.locale, h.content_languages IS NULL FROM users u
			JOIN households h ON h.id = u.household_id WHERE u.id = $1 FOR UPDATE OF u`, sc.UserID).Scan(&old, &derived)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET locale = COALESCE($2, locale), display_name = COALESCE($3, display_name),
			llm_fallback_private = COALESCE($4, llm_fallback_private)
			WHERE id = $1`, sc.UserID, locale, name, p.LLMFallbackPrivate)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if locale != nil && derived && i18n.Locale(old).Language() != i18n.Locale(*locale).Language() {
			// The default content languages hold the members' languages: the household's
			// settings changed with this member's.
			languagesMoved = true
			if err := s.publishHousehold(ctx, tx, sc, map[string]string{port.PayloadSettings: port.SettingsChanged}); err != nil {
				return err
			}
		}
		me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	if err == nil && languagesMoved {
		s.forgetSettings(sc.HouseholdID)
	}
	return me, err
}

// patchLocale checks p's locale fields: the new locale (canonical) or nil, and the fields in error.
func (s *Service) patchLocale(p Patch) (*string, []FieldError) {
	var fields []FieldError
	var fromEnum, fromTag *string
	if p.Locale != nil {
		if l, ok := s.offeredLocale(string(*p.Locale)); ok {
			fromEnum = &l
		} else {
			fields = append(fields, FieldError{Field: "locale", Message: s.localeMessage()})
		}
	}
	if p.LocaleTag != nil {
		if l, ok := s.offeredLocale(*p.LocaleTag); ok {
			fromTag = &l
		} else {
			fields = append(fields, FieldError{Field: "locale_tag", Message: s.localeMessage()})
		}
	}
	if fromEnum != nil && fromTag != nil && *fromEnum != *fromTag {
		fields = append(fields, FieldError{Field: "locale_tag", Message: "must name the same language as locale"})
	}
	if len(fields) > 0 {
		return nil, fields
	}
	if fromTag != nil {
		return fromTag, nil
	}
	return fromEnum, nil
}

// offeredLocale returns s as the canonical locale it names when the registry offers it.
func (s *Service) offeredLocale(v string) (string, bool) {
	l, err := i18n.Parse(v)
	if err != nil || !s.cfg.Locales.Supports(l) {
		return "", false
	}
	return string(l), true
}

// localeMessage names the locales the registry offers, en last ("must be ru or en").
func (s *Service) localeMessage() string {
	var others []string
	for _, l := range s.cfg.Locales.Locales() {
		if l != i18n.Reference {
			others = append(others, string(l))
		}
	}
	if len(others) == 0 {
		return "must be " + string(i18n.Reference)
	}
	return "must be " + strings.Join(others, ", ") + " or " + string(i18n.Reference)
}

// UpdateHousehold changes settings of the caller's household. Either member moves the "load data
// since" date, sets the content languages and confirms relationships ({persons: changed}); the settings of where the household lives (country, region, time zone, currency,
// default language, address) only a member with the owner role changes (ErrOwnerOnly; sending
// the current value is no change). A change publishes identity.household_updated: with the
// direction of the date, so mail and finance catch up on a gap (earlier) and nothing already
// imported is deleted, and {settings: changed} for the others; the UI of every member refreshes.
func (s *Service) UpdateHousehold(ctx context.Context, sc scope.Scope, p HouseholdPatch) (Me, error) {
	var start *time.Time
	var fields []FieldError
	if p.HistoryStart != nil {
		d := dateOnly(*p.HistoryStart)
		today := dateOnly(s.clock.Now())
		if d.Before(MinHistoryStart) || d.After(today) {
			fields = append(fields, FieldError{Field: "history_start",
				Message: fmt.Sprintf("must be between %s and today", MinHistoryStart.Format(time.DateOnly))})
		}
		start = &d
	}
	set, errs := s.cleanSettings(p)
	fields = append(fields, errs...)
	var langs []string
	if p.ContentLanguages != nil {
		langs, errs = cleanContentLanguages(*p.ContentLanguages)
		fields = append(fields, errs...)
	}
	confirms, errs := cleanConfirmations(p.ConfirmRelationships)
	fields = append(fields, errs...)
	if len(fields) > 0 {
		return Me{}, &ValidationError{Fields: fields}
	}
	var me Me
	settingsChanged := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var old time.Time
		// RLS: only the caller's own household is visible and updatable.
		err := tx.QueryRow(ctx, `SELECT history_start FROM households WHERE id = $1 FOR UPDATE`, sc.HouseholdID).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		payload := map[string]string{}
		if start != nil && !start.Equal(old) {
			tag, err := tx.Exec(ctx, `UPDATE households SET history_start = $2 WHERE id = $1`, sc.HouseholdID, *start)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return ErrNotFound
			}
			dir := port.HistoryStartLater
			if start.Before(old) {
				dir = port.HistoryStartEarlier
			}
			payload[port.PayloadHistoryStart] = dir
			s.logger.InfoContext(ctx, "identity: history start changed", "household_id", sc.HouseholdID,
				"from", old.Format(time.DateOnly), "to", start.Format(time.DateOnly))
		}
		var changed []string
		if !set.empty() {
			if changed, err = s.updateSettings(ctx, tx, sc, set); err != nil {
				return err
			}
		}
		if langs != nil {
			moved, err := s.updateContentLanguages(ctx, tx, sc, langs)
			if err != nil {
				return err
			}
			if moved {
				changed = append(changed, "content_languages")
			}
		}
		if len(confirms) > 0 {
			// A confirmed relationship that binds another member is corrected by a plan they approve
			// (owner decision 21, SaveRelationship); the one-time confirmation stays any member's.
			if err := refuseConfirmedCorrections(ctx, tx, sc, confirms); err != nil {
				return err
			}
			moved, err := s.confirmRelationships(ctx, tx, sc, confirms)
			if err != nil {
				return err
			}
			if moved {
				payload[port.PayloadPersons] = port.SettingsChanged
			}
		}
		if len(changed) > 0 {
			settingsChanged = true
			payload[port.PayloadSettings] = port.SettingsChanged
			s.logger.InfoContext(ctx, "identity: household settings changed", "household_id", sc.HouseholdID,
				"fields", strings.Join(changed, ","))
		}
		if len(payload) > 0 {
			if err := s.publishHousehold(ctx, tx, sc, payload); err != nil {
				return err
			}
		}
		me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	if err == nil && settingsChanged {
		s.forgetSettings(sc.HouseholdID)
	}
	return me, err
}

// updateSettings applies set to the household of sc in tx (its row locked) and names the fields
// that changed. Any change needs the owner role; the result must keep the region in the country.
// It writes every setting, so a household not filled yet stores the defaults it read.
func (s *Service) updateSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, set settingsPatch) ([]string, error) {
	st, err := readSettings(ctx, tx, sc.HouseholdID, false)
	if err != nil {
		return nil, err
	}
	next, changed := set.apply(s.effective(ctx, sc, st))
	if len(changed) == 0 {
		return nil, nil
	}
	var role string
	err = tx.QueryRow(ctx, `SELECT role FROM users WHERE id = $1 AND household_id = $2`, sc.UserID, sc.HouseholdID).Scan(&role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if Role(role) != RoleOwner {
		return nil, ErrOwnerOnly
	}
	if msg := checkRegion(next.Country, next.Region); msg != "" {
		return nil, &ValidationError{Fields: []FieldError{{Field: "region", Message: msg}}}
	}
	if err := writeSettings(ctx, tx, keepStoredZone(next, st, slices.Contains(changed, "timezone"))); err != nil {
		return nil, err
	}
	return changed, nil
}

func (s *Service) publishHousehold(ctx context.Context, tx pgx.Tx, sc scope.Scope, payload map[string]string) error {
	if s.pub == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return s.pub.Publish(ctx, tx, events.Event{Kind: port.KindHouseholdUpdated, SubjectKind: port.SubjectHousehold,
		SubjectID: sc.HouseholdID, OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Household,
		Origin: "user", Payload: raw})
}

// HistoryStart implements port.HistoryStart: the household's "load data since" date, read in the
// caller's scope (a job's scope included).
func (s *Service) HistoryStart(ctx context.Context, sc scope.Scope) (time.Time, error) {
	var d time.Time
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT history_start FROM households WHERE id = $1`, sc.HouseholdID).Scan(&d)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	if err != nil {
		return time.Time{}, err
	}
	return dateOnly(d), nil
}

// dateOnly is t's calendar date at 00:00 UTC (a Postgres date scans as UTC midnight already).
func dateOnly(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// loadMe reads the caller of sc with their household, its settings and its members in tx.
func (s *Service) loadMe(ctx context.Context, tx pgx.Tx, sc scope.Scope) (Me, error) {
	var me Me
	var locale, role string
	var st storedSettings
	err := scanSettings(tx.QueryRow(ctx, `SELECT u.id, u.email, u.display_name, u.locale, u.role, u.llm_fallback_private, h.id, h.name,
			h.history_start, `+settingsColumns+`
		FROM users u JOIN households h ON h.id = u.household_id WHERE u.id = $1`, sc.UserID), &st,
		&me.ID, &me.Email, &me.DisplayName, &locale, &role, &me.LLMFallbackPrivate, &me.Household.ID, &me.Household.Name,
		&me.Household.HistoryStart)
	if errors.Is(err, pgx.ErrNoRows) {
		return Me{}, ErrNotFound
	}
	if err != nil {
		return Me{}, err
	}
	me.Role = Role(role)
	me.Household.HistoryStart = dateOnly(me.Household.HistoryStart)
	sc.HouseholdID = me.Household.ID
	me.Household.Settings = s.effective(ctx, sc, st)
	me.LocaleTag = s.cfg.Locales.Resolve(i18n.Locale(locale), i18n.Locale(me.Household.Settings.LocaleDefault))
	me.Locale = legacyLocale(i18n.Chain(me.LocaleTag, i18n.Locale(locale), i18n.Locale(me.Household.Settings.LocaleDefault)))
	// RLS limits users to the caller's household; no WHERE on household needed, but it documents intent.
	rows, err := tx.Query(ctx, `SELECT id, email, display_name, role FROM users WHERE household_id = $1
		ORDER BY role = 'owner' DESC, created_at, email`, me.Household.ID)
	if err != nil {
		return Me{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var m Member
		var r string
		if err := rows.Scan(&m.ID, &m.Email, &m.DisplayName, &r); err != nil {
			return Me{}, err
		}
		m.Role = Role(r)
		me.Household.Members = append(me.Household.Members, m)
	}
	if err := rows.Err(); err != nil {
		return Me{}, err
	}
	people, err := readPeople(ctx, tx, me.Household.ID)
	if err != nil {
		return Me{}, err
	}
	me.Household.Persons, me.Household.Relationships = people.Persons, people.Relationships
	me.EnabledModules = s.units.EnabledModules(ctx, sc)
	me.Packs = s.units.Packs(ctx, sc)
	return me, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
