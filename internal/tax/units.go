package tax

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// German tax units (ADR 0006 §4; migrations/20270204160000_tax_units.sql). Who files together is a
// unit derived from the household's persons and relationships (ADR 0008 §1), not the number of
// members: the calculation, the rules and the filling sheet read Unit.Couple() and the members'
// roles. The derivation (deriveUnit) is the German system's UnitPolicy:
//
//   - a year computes for the household's logins (listPersons' order: the owner role first). While
//     UNIQUE (owner_id, year) exists (the contract release drops it, T10) a household year holds one
//     unit with all of them (UnitInput.MultiUnit is false), so a couple among three adults is
//     still three separate assessments, as before;
//   - two logins married or in a registered partnership on any day of the year are de:couple, the
//     first de:taxpayer, the second de:spouse (Zusammenveranlagung, §26 EStG);
//   - two logins whose only relationships are cohabiting or parent_of, or whose partnership does not
//     reach into the year, are de:single: each assessed alone;
//   - two logins with no relationship between them at all are a couple as before: their persons were
//     filled before the household's first tax year, so the fill never asked (ADR 0008 §1), and a
//     missing relationship is not "not married". The unit is marked assumed and the year raises
//     de:UNIT_CONFIRM until a member enters the relationship;
//   - the migrated marriage that no member confirmed yet is a couple marked pending, with the same
//     finding (owner decision 10);
//   - a household without persons (a database before the persons' fill, or a pure test) derives
//     from its logins alone, as the German code did before units: two are a couple. Such a unit is
//     never stored and raises no finding.
//
// The unit computed with is always the one derived from the relationships as they are now; the
// stored unit is the record of it. Every evaluation links its year (ensureYearUnit), and the start
// links every year and tax person without one (Module.Start), so a year an older release created
// after a rollback is linked at the next start. A stored unit never changes: a year whose
// derivation changes is linked to the matching unit, found or written.
//
// Birth dates are read with the persons but no German rule uses them yet; a login's birth date is
// set only by that person or through a plan they approve (owner decision 23, identity's UpdatePerson),
// so a later age-related rule reads a date the person stands behind.

// Unit kinds and member roles of the German system.
const (
	UnitCouple       = "de:couple"
	UnitSingle       = "de:single"
	UnitRoleTaxpayer = "de:taxpayer"
	UnitRoleSpouse   = "de:spouse"
)

// UnitBasis says what a unit was derived from.
type UnitBasis string

const (
	// UnitBasisLogins: the household has no persons; the unit follows its logins (as before units).
	UnitBasisLogins UnitBasis = "logins"
	// UnitBasisRelationship: a relationship a member entered or confirmed (or none needed: one adult,
	// three or more).
	UnitBasisRelationship UnitBasis = "relationship"
	// UnitBasisPending: the migrated marriage waiting for its one-time confirmation.
	UnitBasisPending UnitBasis = "pending"
	// UnitBasisAssumed: two logins with no relationship between them, computed as a couple.
	UnitBasisAssumed UnitBasis = "assumed"
)

// Unit is a German tax unit with what it was derived from.
type Unit struct {
	taxsys.Unit
	Basis UnitBasis
	// Relationship is the relationship a couple rests on (uuid.Nil: none).
	Relationship uuid.UUID
}

// Couple reports whether the unit files together (de:couple).
func (u Unit) Couple() bool {
	if u.Kind != UnitCouple {
		return false
	}
	_, a := u.ByRole(UnitRoleTaxpayer)
	_, b := u.ByRole(UnitRoleSpouse)
	return a && b
}

// Spouse is the login of the unit's de:spouse (ok false outside a couple).
func (u Unit) Spouse() (uuid.UUID, bool) {
	if !u.Couple() {
		return uuid.Nil, false
	}
	m, _ := u.ByRole(UnitRoleSpouse)
	return m.UserID, true
}

// Taxpayer is the login of the unit's (first) de:taxpayer.
func (u Unit) Taxpayer() (uuid.UUID, bool) {
	m, ok := u.ByRole(UnitRoleTaxpayer)
	return m.UserID, ok
}

// NeedsConfirmation reports a couple that rests on no confirmed relationship (de:UNIT_CONFIRM).
func (u Unit) NeedsConfirmation() bool {
	return u.Couple() && (u.Basis == UnitBasisPending || u.Basis == UnitBasisAssumed)
}

// Storable reports whether every member is a household person: a unit derived from logins alone
// is never stored.
func (u Unit) Storable() bool {
	return u.Basis != UnitBasisLogins && !slices.ContainsFunc(u.Members, func(m taxsys.UnitMember) bool {
		return m.PersonID == uuid.Nil
	})
}

// deriveUnit is the German UnitPolicy (the rules at the top of this file).
func deriveUnit(in taxsys.UnitInput) Unit {
	u := Unit{Unit: taxsys.Unit{Jurisdiction: deJurisdiction, Kind: UnitSingle}, Basis: UnitBasisRelationship}
	byUser := map[uuid.UUID]taxsys.UnitPerson{}
	for _, p := range in.Persons {
		if p.UserID != uuid.Nil {
			byUser[p.UserID] = p
		}
	}
	members := make([]taxsys.UnitMember, 0, len(in.Taxpayers))
	known := len(in.Persons) > 0
	for _, t := range in.Taxpayers {
		m := taxsys.UnitMember{PersonID: t.ID, UserID: t.UserID, Role: UnitRoleTaxpayer}
		if p, ok := byUser[t.UserID]; ok && m.PersonID == uuid.Nil {
			m.PersonID = p.ID
		}
		if m.PersonID == uuid.Nil {
			known = false
		}
		members = append(members, m)
	}
	u.Members = members
	if !known {
		u.Basis = UnitBasisLogins
	}
	// One household year holds one unit (MultiUnit off): a couple only when the year's taxpayers are
	// exactly the two partners.
	if len(members) != 2 {
		return u
	}
	couple := func(basis UnitBasis, rel uuid.UUID) Unit {
		u.Kind, u.Basis, u.Relationship = UnitCouple, basis, rel
		u.Members = []taxsys.UnitMember{members[0], members[1]}
		u.Members[1].Role = UnitRoleSpouse
		return u
	}
	if !known {
		return couple(UnitBasisLogins, uuid.Nil)
	}
	a, b := members[0].PersonID, members[1].PersonID
	related := false
	for _, r := range in.Relationships {
		if !((r.PersonA == a && r.PersonB == b) || (r.PersonA == b && r.PersonB == a)) {
			continue
		}
		related = true // parent and child, cohabiting, a partnership outside the year: known, not a couple
		if (r.Kind == partnerMarried || r.Kind == partnerRegistered) && r.Overlaps(in.Year) {
			if r.Pending {
				return couple(UnitBasisPending, r.ID)
			}
			return couple(UnitBasisRelationship, r.ID)
		}
	}
	if !related {
		return couple(UnitBasisAssumed, uuid.Nil)
	}
	return u
}

// The household's partnership kinds (identity/port; ADR 0008 §1): the ones a German couple rests on.
const (
	partnerMarried    = "married"
	partnerRegistered = "registered_partner"
)

// unitFromLogins is the unit of logins alone (no persons known): pure tests and what-if inputs.
func unitFromLogins(year int, users []uuid.UUID) Unit {
	in := taxsys.UnitInput{Year: year}
	for _, id := range users {
		in.Taxpayers = append(in.Taxpayers, taxsys.UnitPerson{UserID: id, Adult: true})
	}
	return deriveUnit(in)
}

// TaxUnit is the unit the snapshot computes: the derived one the service set, else the one of the
// year's persons alone.
func (s Snapshot) TaxUnit() Unit {
	if s.Unit != nil {
		return *s.Unit
	}
	users := make([]uuid.UUID, len(s.Persons))
	for i, p := range s.Persons {
		users[i] = p.UserID
	}
	return unitFromLogins(s.Year.Year, users)
}

// unit is the unit the input computes: its Unit when that names exactly the input's persons, else
// the unit of the persons alone (a what-if that added or removed a person, a pure test).
func (in Input) unit() Unit {
	users := make([]uuid.UUID, len(in.Persons))
	for i, p := range in.Persons {
		users[i] = p.UserID
	}
	if in.Unit.Kind != "" && len(in.Unit.Members) == len(users) && !slices.ContainsFunc(users, func(id uuid.UUID) bool {
		return !in.Unit.HasUser(id)
	}) {
		return in.Unit
	}
	return unitFromLogins(0, users)
}

// separateShare is the part of the household items without a person (donations, §35a, Unterhalt and
// Krankheitskosten without a person) each person counts when assessed separately: half for each
// spouse (§26a Abs. 2 S. 2 EStG). Persons who are no couple split them as the German code did before
// units, by their number: two (cohabiting adults) half each, one or three and more the whole each. The
// last over-counts; it stays until a household year may hold several units (MultiUnit), so a
// household of three keeps its result.
func separateShare(in Input) decimal.Decimal {
	if in.couple() {
		return half
	}
	if n := len(in.Persons); n > 1 && n < 3 {
		return half
	}
	return decimal.NewFromInt(1)
}

// couple reports whether the input files together.
func (in Input) couple() bool { return in.unit().Couple() }

// spouses are the indexes in in.Persons of the couple's taxpayer and spouse (ok false outside a
// couple).
func (in Input) spouses() (taxpayer, spouse int, ok bool) {
	u := in.unit()
	sp, isCouple := u.Spouse()
	tp, _ := u.Taxpayer()
	if !isCouple {
		return -1, -1, false
	}
	taxpayer = slices.IndexFunc(in.Persons, func(p PersonInput) bool { return p.UserID == tp })
	spouse = slices.IndexFunc(in.Persons, func(p PersonInput) bool { return p.UserID == sp })
	return taxpayer, spouse, taxpayer >= 0 && spouse >= 0
}

// couple reports whether the year's unit files together.
func (c *RuleContext) couple() bool { return c.Input.couple() }

// spousePersons are the couple's taxpayer and spouse as the snapshot lists them.
func (c *RuleContext) spousePersons() (taxpayer, spouse Person, ok bool) {
	ti, si, ok := c.Input.spouses()
	if !ok || ti >= len(c.Persons) || si >= len(c.Persons) {
		return Person{}, Person{}, false
	}
	// Snapshot.Input keeps the persons' order, so the indexes are the snapshot's too.
	return c.Persons[ti], c.Persons[si], true
}

// ---- de:UNIT_CONFIRM ----

// RuleUnitConfirm asks the household once to confirm the relationship its joint assessment rests on.
const RuleUnitConfirm = "UNIT_CONFIRM"

// ruleUnitConfirm raises de:UNIT_CONFIRM on a couple that rests on the migrated marriage nobody
// confirmed, or on no relationship at all; it resolves itself once a member confirms or enters it.
func ruleUnitConfirm(c *RuleContext) []Draft {
	u := c.TaxUnit()
	if !u.NeedsConfirmation() {
		return nil
	}
	variant := "pending"
	if u.Basis == UnitBasisAssumed {
		variant = "assumed"
	}
	tp, sp, ok := c.spousePersons()
	if !ok {
		return nil
	}
	return []Draft{{Key: "unit", Variant: variant, Severity: SevInfo, Form: FormMain,
		Params: map[string]string{"person_a": tp.DisplayName, "person_b": sp.DisplayName}}}
}

// unitDrafts are the German system's unit findings of an evaluation.
func unitDrafts(c *RuleContext) []Draft {
	out := ruleUnitConfirm(c)
	for i := range out {
		out[i].RuleID = RuleUnitConfirm
	}
	return out
}

// ---- the start's backfill and the multi-unit switch ----

// Start implements module.Module: it reads whether the old uniqueness of tax years still exists
// (multi-unit features stay off while it does) and links every tax year and tax person without its
// unit or person (BackfillUnits). Neither stops the start: an unlinked year is linked by its next
// evaluation, so a failure is logged.
func (m *Module) Start(ctx context.Context) error {
	if m.deps.DB == nil {
		return nil
	}
	logger := m.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	multi, err := MultiUnitEnabled(ctx, m.deps.DB)
	if err != nil {
		logger.ErrorContext(ctx, "tax: the uniqueness of tax years not read; multi-unit features stay off", "error", err)
		multi = false
	}
	m.svc.multiUnit = multi
	if err := BackfillUnits(ctx, m.deps.DB, logger); err != nil {
		logger.ErrorContext(ctx, "tax: tax units not linked; the next start or evaluation tries again", "error", err)
	}
	return nil
}

// MultiUnit reports whether the start found UNIQUE (owner_id, year) of tax years gone (the contract
// release, T10). Until then nothing derives several units per household year; after it, the feature
// that does (a second unit in a household, two jurisdictions in the year of a move) checks this first.
func (s *Service) MultiUnit() bool { return s.multiUnit }

// MultiUnitEnabled reports whether the contract release dropped UNIQUE (owner_id, year) of tax years
// (ADR 0006 §4): only then may a household hold several units in one year.
func MultiUnitEnabled(ctx context.Context, db SystemDB) (bool, error) {
	var old bool
	err := db.AsSystem(ctx, "tax: the uniqueness of tax years", func(tx pgx.Tx) error {
		var err error
		old, err = oldYearUnique(ctx, tx)
		return err
	})
	if err != nil {
		return false, err // unknown: the multi-unit features stay off
	}
	return !old, nil
}

// BackfillUnits links every tax year without a unit, and every tax person without a person, in the
// scope of the year's owner (ADR 0006 §4, ADR 0011 §2), idempotently: the years are found as the
// system role (ids only) and each is linked in a transaction of its own under an advisory lock. A
// year whose household has no persons yet stays unlinked until a later start.
func BackfillUnits(ctx context.Context, db interface {
	DB
	SystemDB
}, logger *slog.Logger) error {
	var targets []unlinkedYear
	err := db.AsSystem(ctx, "tax: years without their unit", func(tx pgx.Tx) error {
		var err error
		targets, err = unlinkedYears(ctx, tx)
		return err
	})
	if err != nil {
		return fmt.Errorf("tax: years without their unit: %w", err)
	}
	linked := 0
	var errs []error
	for _, t := range targets {
		sc := scope.Scope{UserID: t.owner, HouseholdID: t.household}
		var ok bool
		err := db.InScope(ctx, sc, func(tx pgx.Tx) error {
			y, err := getYearByID(ctx, tx, t.year)
			if errors.Is(err, ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			persons, err := listPersons(ctx, tx, y.ID)
			if err != nil {
				return err
			}
			u, err := yearUnit(ctx, tx, y.Year, persons)
			if err != nil {
				return err
			}
			ok, err = linkYearUnit(ctx, tx, sc, y, u)
			return err
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("tax: link the unit of year %s: %w", t.year, err))
			continue
		}
		if ok {
			linked++
		}
	}
	if linked > 0 && logger != nil {
		logger.InfoContext(ctx, "tax: tax units linked", "years", linked)
	}
	return errors.Join(errs...)
}

// yearUnit derives the unit of a year in tx from the household's persons and relationships as the
// caller sees them.
func yearUnit(ctx context.Context, tx pgx.Tx, year int, persons []Person) (Unit, error) {
	in, err := unitInput(ctx, tx, year)
	if err != nil {
		return Unit{}, err
	}
	for _, p := range persons {
		in.Taxpayers = append(in.Taxpayers, taxsys.UnitPerson{UserID: p.UserID, Adult: true})
	}
	return deriveUnit(in), nil
}

// ensureYearUnit links a stored year to the unit derived now (an evaluation's first step); a year
// not stored yet or a unit of logins alone is left as it is.
func ensureYearUnit(ctx context.Context, tx pgx.Tx, sc scope.Scope, y Year) (Unit, error) {
	persons, err := listPersons(ctx, tx, y.ID)
	if err != nil {
		return Unit{}, err
	}
	u, err := yearUnit(ctx, tx, y.Year, persons)
	if err != nil || y.ID == uuid.Nil {
		return u, err
	}
	_, err = linkYearUnit(ctx, tx, sc, y, u)
	return u, err
}

var _ taxsys.UnitPolicy = deSystem{}

// DeriveUnit implements taxsys.UnitPolicy.
func (deSystem) DeriveUnit(in taxsys.UnitInput) taxsys.Unit { return deriveUnit(in).Unit }

// classifyInstructionsFor is the purchase classifier's instruction for sc's household: its pack's
// fragments and the unit of the running year (texts_prompts.go), derived as an evaluation does.
func (s *Service) classifyInstructionsFor(ctx context.Context, sc scope.Scope) (prompts.Rendered, error) {
	var u Unit
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		year := s.clock.Now().Year()
		y, err := findYear(ctx, tx, year, false)
		if errors.Is(err, ErrNotFound) {
			y, err = Year{}, nil
		}
		if err != nil {
			return err
		}
		persons, err := listPersons(ctx, tx, y.ID)
		if err != nil {
			return err
		}
		u, err = yearUnit(ctx, tx, year, persons)
		return err
	})
	if err != nil {
		return prompts.Rendered{}, err
	}
	return classifyInstructions(prompts.For(ctx, sc), u), nil
}
