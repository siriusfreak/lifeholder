package taxsys

import (
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
)

// Tax units (ADR 0006 §4): who files together, separate from the household. Persons and
// relationships are household facts (ADR 0008 §1); a system derives its units from them (UnitPolicy)
// and the engine stores the result (tax_units, tax_unit_members) and links every year to its unit.
// A unit's kind and its members' roles are namespaced by the system ("de:couple", "de:spouse",
// "nl:fiscal_partners"); the engine compares them, never interprets them.

// unitShape is tax_units.kind's and tax_unit_members.role's CHECK.
var unitShape = regexp.MustCompile(`^[a-z]{2}:[a-z_]{1,40}$`)

// ValidUnitKey reports whether s has the shape of a unit kind or member role.
func ValidUnitKey(s string) bool { return unitShape.MatchString(s) }

// Unit is one tax unit of a year as a system derived it.
type Unit struct {
	// ID is the stored unit (uuid.Nil while it is only derived).
	ID           uuid.UUID
	Jurisdiction string
	Kind         string
	// Members in the system's order (DE: the taxpayer first).
	Members []UnitMember
}

// UnitMember is one person of a unit.
type UnitMember struct {
	// PersonID is the household person (uuid.Nil: the household has no persons yet, a unit derived
	// for an older database or a pure test, which is never stored).
	PersonID uuid.UUID
	// UserID is the person's login (uuid.Nil for a person without one).
	UserID uuid.UUID
	Role   string
	// From and To bound a member for part of the period (dates at 00:00 UTC); nil is the whole.
	From, To *time.Time
}

// ByRole is the first member with role.
func (u Unit) ByRole(role string) (UnitMember, bool) {
	i := slices.IndexFunc(u.Members, func(m UnitMember) bool { return m.Role == role })
	if i < 0 {
		return UnitMember{}, false
	}
	return u.Members[i], true
}

// HasUser reports whether a member is user's person.
func (u Unit) HasUser(user uuid.UUID) bool {
	return user != uuid.Nil && slices.ContainsFunc(u.Members, func(m UnitMember) bool { return m.UserID == user })
}

// Same reports whether u and o have the same jurisdiction, kind and members with the same roles in
// the same order (the stored unit a year may keep).
func (u Unit) Same(o Unit) bool {
	return u.Jurisdiction == o.Jurisdiction && u.Kind == o.Kind && slices.EqualFunc(u.Members, o.Members,
		func(a, b UnitMember) bool {
			return a.PersonID == b.PersonID && a.UserID == b.UserID && a.Role == b.Role && sameDate(a.From, b.From) &&
				sameDate(a.To, b.To)
		})
}

func sameDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

// UnitPerson is a household person as a unit policy reads it.
type UnitPerson struct {
	ID     uuid.UUID
	UserID uuid.UUID // uuid.Nil: no login
	Adult  bool
	// BirthDate at 00:00 UTC; nil when unknown. Only the person sets their own (owner decision 23).
	BirthDate *time.Time
}

// UnitRelationship is a dated relationship between two persons as a unit policy reads it.
type UnitRelationship struct {
	ID               uuid.UUID
	PersonA, PersonB uuid.UUID
	// Kind is the household's kind: married, registered_partner, cohabiting, parent_of.
	Kind string
	// ValidFrom and ValidTo bound it (dates, inclusive); nil is open.
	ValidFrom, ValidTo *time.Time
	// Pending: a relationship assumed by the start's backfill that no member confirmed yet.
	Pending bool
}

// Overlaps reports whether r holds on at least one day of year.
func (r UnitRelationship) Overlaps(year int) bool {
	first := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC)
	last := time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
	return (r.ValidFrom == nil || !r.ValidFrom.After(last)) && (r.ValidTo == nil || !r.ValidTo.Before(first))
}

// UnitInput is what a unit policy derives a year's units from.
type UnitInput struct {
	Year int
	// Taxpayers are the persons the year computes for, in the engine's order (DE: the member with
	// the owner role first, then by joining); Persons are every person of the household,
	// Relationships every relationship, as the viewer sees them. Persons is empty on a database
	// whose household has no persons yet.
	Taxpayers     []UnitPerson
	Persons       []UnitPerson
	Relationships []UnitRelationship
	// MultiUnit is false while the old uniqueness of tax years (UNIQUE (owner_id, year)) exists:
	// a household year then holds one unit with every taxpayer (ADR 0006 §4).
	MultiUnit bool
}

// UnitPolicy is the optional part of a System that derives its units; a system without one
// computes every household year as a single unit of its taxpayers.
type UnitPolicy interface {
	DeriveUnit(in UnitInput) Unit
}
