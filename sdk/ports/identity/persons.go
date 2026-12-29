package identity

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Persons and relationships (ADR 0008 §1): users are the logins; a person is anybody the household's
// records talk about, with a login (every member) or without one (a child, a supported parent). A
// relationship is a dated fact between two persons, from which a tax system derives who files together
// (ADR 0006 §4).

// Kinds of a person. Every login is an adult in R2 (children have no login, owner decision 12).
const (
	PersonAdult = "adult"
	PersonChild = "child"
)

// Kinds of a relationship. Married and registered partners are partnerships (Partnership); a parent_of
// relationship reads "PersonA is a parent of PersonB".
const (
	RelationshipMarried           = "married"
	RelationshipRegisteredPartner = "registered_partner"
	RelationshipCohabiting        = "cohabiting"
	RelationshipParentOf          = "parent_of"
)

// Sources of a relationship: entered by a member, or assumed by the start's backfill from the household
// as it was before persons existed (a household of two with tax years is a married couple to the German
// tax code), which a member confirms once.
const (
	SourceUser     = "user"
	SourceMigrated = "migrated"
)

// PayloadPersons is the key of identity.household_updated when the household's persons or relationships
// changed ({"persons": "changed"}, SettingsChanged as its value).
const PayloadPersons = "persons"

// Person is one person of the household.
type Person struct {
	ID uuid.UUID
	// UserID is the person's login; uuid.Nil for a person without one.
	UserID uuid.UUID
	// Kind is PersonAdult or PersonChild.
	Kind string
	// DisplayName is the member's display name for a login (as members see it), else the person's.
	DisplayName string
	// BirthDate is the date of birth at 00:00 UTC; nil when unknown.
	BirthDate *time.Time
}

// Adult reports whether p is an adult.
func (p Person) Adult() bool { return p.Kind == PersonAdult }

// Relationship is one dated fact between two persons of the household.
type Relationship struct {
	ID uuid.UUID
	// PersonA and PersonB are the two persons; for RelationshipParentOf, PersonA is the parent.
	PersonA, PersonB uuid.UUID
	Kind             string
	// ValidFrom and ValidTo bound the relationship (dates at 00:00 UTC, both inclusive); nil is open.
	ValidFrom, ValidTo *time.Time
	// Source is SourceUser or SourceMigrated.
	Source string
	// ConfirmedAt and ConfirmedBy say when and which member confirmed the relationship; nil and
	// uuid.Nil while nobody did.
	ConfirmedAt *time.Time
	ConfirmedBy uuid.UUID
}

// Partnership reports whether r is a marriage or a registered partnership: the relationships a tax
// system may treat as spouses.
func (r Relationship) Partnership() bool {
	return r.Kind == RelationshipMarried || r.Kind == RelationshipRegisteredPartner
}

// NeedsConfirmation reports whether r is a migrated relationship no member confirmed yet: the app asks
// once (owner decision 10).
func (r Relationship) NeedsConfirmation() bool {
	return r.Source == SourceMigrated && r.ConfirmedAt == nil
}

// ValidOn reports whether r holds on day d (compared as calendar dates).
func (r Relationship) ValidOn(d time.Time) bool {
	day := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	if r.ValidFrom != nil && day.Before(*r.ValidFrom) {
		return false
	}
	if r.ValidTo != nil && day.After(*r.ValidTo) {
		return false
	}
	return true
}

// Involves reports whether person is one of r's two persons.
func (r Relationship) Involves(person uuid.UUID) bool {
	return r.PersonA == person || r.PersonB == person
}

// Other is the other person of r than person (uuid.Nil when person is neither).
func (r Relationship) Other(person uuid.UUID) uuid.UUID {
	switch person {
	case r.PersonA:
		return r.PersonB
	case r.PersonB:
		return r.PersonA
	}
	return uuid.Nil
}

// People are the household's persons and relationships as the caller sees them. Persons are in member
// order: the persons with a login in the order their users joined (users.created_at, id), then the
// others by creation; relationships by creation.
type People struct {
	Persons       []Person
	Relationships []Relationship
}

// Adults counts the adult persons.
func (p People) Adults() int {
	n := 0
	for _, x := range p.Persons {
		if x.Adult() {
			n++
		}
	}
	return n
}

// Children counts the persons who are children.
func (p People) Children() int { return len(p.Persons) - p.Adults() }

// Person finds a person by id.
func (p People) Person(id uuid.UUID) (Person, bool) {
	i := slices.IndexFunc(p.Persons, func(x Person) bool { return x.ID == id })
	if i < 0 {
		return Person{}, false
	}
	return p.Persons[i], true
}

// ByUser finds the person of a login.
func (p People) ByUser(user uuid.UUID) (Person, bool) {
	if user == uuid.Nil {
		return Person{}, false
	}
	i := slices.IndexFunc(p.Persons, func(x Person) bool { return x.UserID == user })
	if i < 0 {
		return Person{}, false
	}
	return p.Persons[i], true
}

// Partner is the person whom person is married to or in a registered partnership with on day d, and
// that relationship; ok is false when there is none.
func (p People) Partner(person uuid.UUID, d time.Time) (Person, Relationship, bool) {
	for _, r := range p.Relationships {
		if !r.Partnership() || !r.Involves(person) || !r.ValidOn(d) {
			continue
		}
		if other, ok := p.Person(r.Other(person)); ok {
			return other, r, true
		}
	}
	return Person{}, Relationship{}, false
}

// Pending are the relationships that wait for their one-time confirmation.
func (p People) Pending() []Relationship {
	var out []Relationship
	for _, r := range p.Relationships {
		if r.NeedsConfirmation() {
			out = append(out, r)
		}
	}
	return out
}

// Persons reads the household's persons and relationships in the caller's scope (a job's scope
// included): what the caller may see of them, which is every household row.
type Persons interface {
	People(ctx context.Context, s scope.Scope) (People, error)
}

// FixedPeople is a Persons that always answers the same people (tests, modules built without identity).
type FixedPeople People

// People implements Persons.
func (f FixedPeople) People(context.Context, scope.Scope) (People, error) {
	return People{Persons: slices.Clone(f.Persons), Relationships: slices.Clone(f.Relationships)}, nil
}
