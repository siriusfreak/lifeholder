package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The first-run setup (ADR 0004 §4, ADR 0008 §8): on a fresh installation the owner chooses the country pack,
// one of the compiled packs or no country pack, in a form; packs are enabled only at startup, so the process
// then restarts and the next start enables the chosen one. Units are never added to a running component graph.
//
// The marker is households.setup (20270204190000_identity_household_setup.sql). Seed writes 'pending' on the
// first household of a fresh installation, the one it inserts into an empty households table, when the
// composition root offers the setup (SetupConfig.Offer: the operator chose no country in the configuration). A
// household from before this release, one `lifeholder household create` writes and every household of an
// installation that offers no setup stay NULL and never see the form. The choice writes the household's
// country, region, time zone and currency, and 'pack' or 'none', once, in the owner-role member's scope. The
// next start reads it: a household's country chooses its pack as before (pack.Select), and 'none'
// (NoPackChosen) stands for LIFEHOLDER_PACKS=none while that is unset.

// Values of households.setup.
const (
	SetupPending = "pending"
	SetupChosen  = "pack"
	SetupNone    = "none"
)

// SetupPack is a compiled country pack as the setup form offers it: its id and the settings a household of its
// country starts with (pack.Manifest and its Defaults).
type SetupPack struct {
	ID       string
	Country  string
	Region   string
	Timezone string
	Currency string
}

// SetupConfig is the first-run setup the composition root offers (WithSetup).
type SetupConfig struct {
	// Offer: this installation asks the owner of its first household for the country pack. The root offers it
	// unless the operator chose already (LIFEHOLDER_PACKS, HOUSEHOLD_COUNTRY or HOUSEHOLD_REGION set) or the
	// process runs the demo.
	Offer bool
	// Packs are the compiled packs, by id.
	Packs []SetupPack
	// Enabled are the packs this process enabled (pack.Set.IDs): a choice that keeps them needs no restart.
	Enabled []string
	// MultiCountry: the installation allows several enabled packs (LIFEHOLDER_MULTI_COUNTRY=1). Without it a
	// choice whose pack differs from the pack of another household's country is refused, because the next
	// start would stop on two packs.
	MultiCountry bool
	// Restart asks the process to restart itself under the same arguments, after the answer of the call that
	// chose has gone out (graceful shutdown, then the binary re-executes itself). It must not block. Nil: the
	// operator restarts the process, and the form says so.
	Restart func()
}

// WithSetup configures the first-run setup.
func WithSetup(c SetupConfig) Option { return func(s *Service) { s.setup = c } }

// seedState is what Seed writes into the setup column of a fresh installation's first household.
func (c SetupConfig) seedState() *string {
	if !c.Offer {
		return nil
	}
	v := SetupPending
	return &v
}

func (c SetupConfig) pack(id string) (SetupPack, bool) {
	i := slices.IndexFunc(c.Packs, func(p SetupPack) bool { return p.ID == id })
	if i < 0 {
		return SetupPack{}, false
	}
	return c.Packs[i], true
}

// Setup is the state of the first-run setup as the caller sees it.
type Setup struct {
	// Pending: the caller's household waits for the choice.
	Pending bool
	// CanComplete: the caller chooses (a member with the owner role of a pending household; never an agent).
	CanComplete bool
	// Packs are the compiled packs; Enabled the packs this process runs with. Both only while pending.
	Packs   []SetupPack
	Enabled []string
	// Restarts: the process restarts itself after a choice that needs it; otherwise the operator restarts it.
	Restarts bool
	// Country, Timezone and Currency are the household's settings now (the form's preselection).
	Country, Timezone, Currency string
}

// SetupChoice is the owner's answer.
type SetupChoice struct {
	// Pack is a compiled pack's id; "" chooses no country pack.
	Pack string
	// Country, Timezone and Currency are the household's settings with no country pack: the country is
	// required, the zone too, the currency is EUR when empty. With a pack they are the pack's and must be
	// empty.
	Country, Timezone, Currency string
}

// SetupResult is what a choice did.
type SetupResult struct {
	Setup Setup
	Me    Me
	// RestartNeeded: the next start enables other packs than this process runs with. Restarting: the process
	// restarts itself now (SetupConfig.Restart); RestartNeeded without it means the operator restarts it.
	RestartNeeded, Restarting bool
}

// ErrSetupClosed is a choice for a household that waits for none (chosen already, or never asked).
var ErrSetupClosed = errors.New("identity: no first-run setup is pending")

// GetSetup reads the first-run setup of the caller's household.
func (s *Service) GetSetup(ctx context.Context, sc scope.Scope) (Setup, error) {
	var out Setup
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		st, role, err := readSetup(ctx, tx, sc, false)
		if err != nil {
			return err
		}
		out, err = s.setupView(ctx, tx, sc, st, role)
		return err
	})
	return out, err
}

func (s *Service) setupView(ctx context.Context, tx pgx.Tx, sc scope.Scope, state *string, role Role) (Setup, error) {
	if !s.setup.Offer || state == nil || *state != SetupPending {
		return Setup{}, nil
	}
	stored, err := readSettings(ctx, tx, sc.HouseholdID, false)
	if err != nil {
		return Setup{}, err
	}
	hh := s.effective(ctx, sc, stored)
	return Setup{Pending: true, CanComplete: role == RoleOwner && !fromAgent(ctx), Packs: slices.Clone(s.setup.Packs),
		Enabled: slices.Clone(s.setup.Enabled), Restarts: s.setup.Restart != nil, Country: hh.Country,
		Timezone: hh.Timezone, Currency: hh.Currency}, nil
}

// readSetup reads the setup column of the caller's household (RLS: their own only) and the caller's role.
func readSetup(ctx context.Context, tx pgx.Tx, sc scope.Scope, forUpdate bool) (*string, Role, error) {
	q := `SELECT h.setup, u.role FROM households h JOIN users u ON u.household_id = h.id AND u.id = $2 WHERE h.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF h`
	}
	var state *string
	var role string
	err := tx.QueryRow(ctx, q, sc.HouseholdID, sc.UserID).Scan(&state, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	return state, Role(role), err
}

// cleanChoice checks in and returns the settings it writes and the packs the next start enables.
func (s *Service) cleanChoice(in SetupChoice) (settingsPatch, []string, []FieldError) {
	norm := func(v string, upper bool) string {
		v = strings.TrimSpace(v)
		if upper {
			v = strings.ToUpper(v)
		}
		return v
	}
	id := strings.ToLower(strings.TrimSpace(in.Pack))
	country, zone, ccy := norm(in.Country, true), norm(in.Timezone, false), norm(in.Currency, true)
	var fields []FieldError
	if id != "" {
		p, ok := s.setup.pack(id)
		if !ok {
			ids := make([]string, len(s.setup.Packs))
			for i, p := range s.setup.Packs {
				ids[i] = p.ID
			}
			msg := "must be a compiled pack or empty for no country pack"
			if len(ids) > 0 {
				msg = fmt.Sprintf("must be one of the compiled packs (%s) or empty for no country pack", strings.Join(ids, ", "))
			}
			return settingsPatch{}, nil, []FieldError{{Field: "pack", Message: msg}}
		}
		for _, f := range []struct{ name, v string }{{"country", country}, {"timezone", zone}, {"currency", ccy}} {
			if f.v != "" {
				fields = append(fields, FieldError{Field: f.name, Message: "comes from the pack: leave it empty"})
			}
		}
		return settingsPatch{country: &p.Country, region: &p.Region, timezone: &p.Timezone, currency: &p.Currency},
			[]string{p.ID}, fields
	}
	if country == "" {
		fields = append(fields, FieldError{Field: "country", Message: "is required without a country pack"})
	} else if msg := checkCountry(country); msg != "" {
		fields = append(fields, FieldError{Field: "country", Message: msg})
	}
	if zone == "" {
		fields = append(fields, FieldError{Field: "timezone", Message: "is required without a country pack"})
	} else if msg := checkTimezone(zone); msg != "" {
		fields = append(fields, FieldError{Field: "timezone", Message: msg})
	}
	if ccy == "" {
		ccy = "EUR"
	} else if msg := checkCurrency(ccy); msg != "" {
		fields = append(fields, FieldError{Field: "currency", Message: msg})
	}
	// A country without a pack is its own region (ADR 0005): no pack knows its subdivisions.
	region := country
	return settingsPatch{country: &country, region: &region, timezone: &zone, currency: &ccy}, []string{}, fields
}

// CompleteSetup stores the owner's choice of the first-run setup: the household's country, region, zone and
// currency (the pack's, or those given with no country pack) and the marker, in one transaction of the caller's
// scope; only a member with the owner role, once, never an agent. When the next start enables other packs than
// this process, it asks the process to restart (SetupConfig.Restart).
func (s *Service) CompleteSetup(ctx context.Context, sc scope.Scope, in SetupChoice) (SetupResult, error) {
	if fromAgent(ctx) {
		return SetupResult{}, fmt.Errorf("%w: an agent does not choose the country pack", actions.ErrForbidden)
	}
	if !s.setup.Offer {
		return SetupResult{}, ErrSetupClosed
	}
	set, next, fields := s.cleanChoice(in)
	if len(fields) > 0 {
		return SetupResult{}, &ValidationError{Fields: fields}
	}
	marker := SetupChosen
	if len(next) == 0 {
		marker = SetupNone
	}
	// Only the owner of a pending household learns what the other households run (checkOtherHouseholds
	// reads them as the system role); the transaction below checks both again under its lock.
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		state, role, err := readSetup(ctx, tx, sc, false)
		if err != nil {
			return err
		}
		if state == nil || *state != SetupPending {
			return ErrSetupClosed
		}
		if role != RoleOwner {
			return ErrOwnerOnly
		}
		return nil
	}); err != nil {
		return SetupResult{}, err
	}
	if err := s.checkOtherHouseholds(ctx, sc, next); err != nil {
		return SetupResult{}, err
	}
	var res SetupResult
	settingsChanged := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		state, role, err := readSetup(ctx, tx, sc, true)
		if err != nil {
			return err
		}
		if state == nil || *state != SetupPending {
			return ErrSetupClosed
		}
		if role != RoleOwner {
			return ErrOwnerOnly
		}
		st, err := readSettings(ctx, tx, sc.HouseholdID, false)
		if err != nil {
			return err
		}
		hh, changed := set.apply(s.effective(ctx, sc, st))
		if msg := checkRegion(hh.Country, hh.Region); msg != "" {
			return &ValidationError{Fields: []FieldError{{Field: "region", Message: msg}}}
		}
		// Every setting is written, so a household whose fill has not run stores what it read.
		if err := writeSettings(ctx, tx, keepStoredZone(hh, st, slices.Contains(changed, "timezone"))); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE households SET setup = $2 WHERE id = $1`, sc.HouseholdID, marker); err != nil {
			return err
		}
		if len(changed) > 0 {
			settingsChanged = true
			if err := s.publishHousehold(ctx, tx, sc, map[string]string{port.PayloadSettings: port.SettingsChanged}); err != nil {
				return err
			}
		}
		res.Me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	if err != nil {
		return SetupResult{}, err
	}
	if settingsChanged {
		s.forgetSettings(sc.HouseholdID)
	}
	res.RestartNeeded = !sameIDs(next, s.setup.Enabled)
	s.logger.InfoContext(ctx, "identity: first-run setup chosen", "household_id", sc.HouseholdID, "packs", next,
		"country", *set.country, "restart_needed", res.RestartNeeded)
	if res.RestartNeeded && s.setup.Restart != nil {
		res.Restarting = true
		s.setup.Restart()
	}
	return res, nil
}

// checkOtherHouseholds refuses a choice the next start could not run with, because the installation has other
// households (an operator's `lifeholder household create` before the owner chose): no country pack would turn
// the pack of their country off (NoPackChosen applies to the whole installation), and a second pack stops the
// start unless the installation allows several. It reads the other households' countries through the system
// role, as pack.Startup does; an empty country counts as DE there (pack.LegacyCountry).
func (s *Service) checkOtherHouseholds(ctx context.Context, sc scope.Scope, next []string) error {
	var countries []string
	err := s.db.AsSystem(ctx, "identity: the countries of the other households before the first-run setup's choice", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT coalesce(nullif(country, ''), 'DE') FROM households WHERE id <> $1`, sc.HouseholdID)
		if err != nil {
			return err
		}
		countries, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return err
	}
	var others []string
	for _, c := range countries {
		if i := slices.IndexFunc(s.setup.Packs, func(p SetupPack) bool { return strings.EqualFold(p.Country, c) }); i >= 0 &&
			!slices.Contains(others, s.setup.Packs[i].ID) {
			others = append(others, s.setup.Packs[i].ID)
		}
	}
	if len(others) == 0 {
		return nil
	}
	slices.Sort(others)
	if len(next) == 0 {
		return &ValidationError{Fields: []FieldError{{Field: "pack", Message: fmt.Sprintf(
			"other households of this installation run the %s pack: no country pack would turn it off for them", strings.Join(others, ", "))}}}
	}
	if !s.setup.MultiCountry && (len(others) > 1 || others[0] != next[0]) {
		return &ValidationError{Fields: []FieldError{{Field: "pack", Message: fmt.Sprintf(
			"other households of this installation run the %s pack: a second pack needs LIFEHOLDER_MULTI_COUNTRY=1", strings.Join(others, ", "))}}}
	}
	return nil
}

func sameIDs(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// NoPackChosen reports whether the owner of a household chose no country pack in the first-run setup, through
// the system role (the composition root asks before the packs are chosen, when no scope exists): the start
// then enables none, as LIFEHOLDER_PACKS=none would, unless LIFEHOLDER_PACKS is set.
func NoPackChosen(ctx context.Context, d DB) (bool, error) {
	var none bool
	err := d.AsSystem(ctx, "identity: whether the first-run setup chose no country pack", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM households WHERE setup = $1)`, SetupNone).Scan(&none)
	})
	return none, err
}
