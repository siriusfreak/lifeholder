package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Persons and relationships (ADR 0008 §1; migrations/20270204110000_identity_household_persons.sql). Every
// login has an adult person, filled at every start (FillPersons); people without a login and relationships
// a member enters come with household administration (H5). The one relationship identity assumes itself is
// the migrated marriage of a household of two with tax years, which a member confirms once
// (HouseholdPatch.ConfirmRelationships).

var _ port.Persons = (*Service)(nil)

// RelationshipConfirmation confirms a relationship (port.Relationship.NeedsConfirmation), optionally
// correcting it: Kind (nil = unchanged) is one of the partnership kinds married, registered_partner or
// cohabiting and replaces one of them only; ValidFrom (nil = unchanged) is the day it began.
type RelationshipConfirmation struct {
	ID        uuid.UUID
	Kind      *string
	ValidFrom *time.Time
}

// MaxConfirmations bounds the confirmations of one UpdateHousehold.
const MaxConfirmations = 20

// partnershipKinds are the kinds a confirmation may set: a couple's relationship, never parent_of.
var partnershipKinds = []string{port.RelationshipMarried, port.RelationshipRegisteredPartner, port.RelationshipCohabiting}

// People implements port.Persons: the household's persons and relationships, in the caller's scope.
func (s *Service) People(ctx context.Context, sc scope.Scope) (port.People, error) {
	var p port.People
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		p, err = readPeople(ctx, tx, sc.HouseholdID)
		return err
	})
	return p, err
}

// readPeople reads the persons and relationships of household in tx (RLS: what the caller sees). A login's
// name is the member's display name while it has one.
func readPeople(ctx context.Context, tx pgx.Tx, household uuid.UUID) (port.People, error) {
	out := port.People{Persons: []port.Person{}, Relationships: []port.Relationship{}}
	rows, err := tx.Query(ctx, `SELECT p.id, p.user_id, p.kind, COALESCE(NULLIF(btrim(u.display_name), ''), p.display_name),
			p.birth_date
		FROM household_persons p LEFT JOIN users u ON u.id = p.user_id
		WHERE p.household_id = $1
		ORDER BY u.created_at NULLS LAST, u.id NULLS LAST, p.created_at, p.id`, household)
	if err != nil {
		return out, err
	}
	out.Persons, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Person, error) {
		var p port.Person
		var user *uuid.UUID
		err := r.Scan(&p.ID, &user, &p.Kind, &p.DisplayName, &p.BirthDate)
		if user != nil {
			p.UserID = *user
		}
		p.BirthDate = utcDate(p.BirthDate)
		return p, err
	})
	if err != nil {
		return out, err
	}
	rows, err = tx.Query(ctx, `SELECT id, person_a, person_b, kind, valid_from, valid_to, source, confirmed_at, confirmed_by
		FROM household_relationships WHERE household_id = $1 ORDER BY created_at, id`, household)
	if err != nil {
		return out, err
	}
	out.Relationships, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (port.Relationship, error) {
		var x port.Relationship
		var by *uuid.UUID
		err := r.Scan(&x.ID, &x.PersonA, &x.PersonB, &x.Kind, &x.ValidFrom, &x.ValidTo, &x.Source, &x.ConfirmedAt, &by)
		if by != nil {
			x.ConfirmedBy = *by
		}
		x.ValidFrom, x.ValidTo = utcDate(x.ValidFrom), utcDate(x.ValidTo)
		if x.ConfirmedAt != nil {
			t := x.ConfirmedAt.UTC()
			x.ConfirmedAt = &t
		}
		return x, err
	})
	return out, err
}

// utcDate is d as a date at 00:00 UTC (a Postgres date scans as UTC midnight already).
func utcDate(d *time.Time) *time.Time {
	if d == nil {
		return nil
	}
	v := dateOnly(*d)
	return &v
}

// personsLock serialises one household's fill across processes starting at once.
const personsLock = "lifeholder.identity.persons:"

// FillPersons gives every login without a person an adult person (ADR 0008 §1, ADR 0011 §2), at every
// start, so a user an older release created after a rollback gets one at the next start. Households are
// enumerated as the system role (ids only) and written in the scope of one of their members, the owner
// first: the persons of a household are that member's rows (owner_id: who created the row), which every
// member sees and updates.
//
// A household that gets its first persons this way, with exactly two users and at least one tax year,
// also gets a married relationship between them with source migrated: the German tax code treats such a
// household as a married couple (joint assessment), and the relationship says so explicitly until a member
// confirms or corrects it (owner decision 10). No other household is assumed married, and a household
// that already has persons is never given one later (a second member who joins is not assumed to be a
// spouse). The fill writes no event; Module.Start logs its error instead of failing the start.
func (s *Service) FillPersons(ctx context.Context) error {
	type target struct {
		sc                   scope.Scope
		users                int
		hadPersons, taxYears bool
	}
	var targets []target
	orphans := 0
	err := s.db.AsSystem(ctx, "identity: households with logins without a person", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT h.id, o.id,
				(SELECT count(*) FROM users u WHERE u.household_id = h.id),
				EXISTS (SELECT 1 FROM household_persons p WHERE p.household_id = h.id),
				EXISTS (SELECT 1 FROM tax_years y WHERE y.household_id = h.id)
			FROM households h
			LEFT JOIN LATERAL (SELECT id FROM users WHERE household_id = h.id
				ORDER BY role = 'owner' DESC, created_at, id LIMIT 1) o ON true
			WHERE EXISTS (SELECT 1 FROM users u WHERE u.household_id = h.id
				AND NOT EXISTS (SELECT 1 FROM household_persons p WHERE p.user_id = u.id))
			ORDER BY h.created_at, h.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t target
			var member *uuid.UUID
			if err := rows.Scan(&t.sc.HouseholdID, &member, &t.users, &t.hadPersons, &t.taxYears); err != nil {
				return err
			}
			if member == nil {
				orphans++
				continue
			}
			t.sc.UserID = *member
			targets = append(targets, t)
		}
		return rows.Err()
	})
	if err != nil {
		return fmt.Errorf("identity: households with logins without a person: %w", err)
	}
	var errs []error
	for _, t := range targets {
		marry := !t.hadPersons && t.users == 2 && t.taxYears
		added, married, err := s.fillHouseholdPersons(ctx, t.sc, marry)
		if err != nil {
			errs = append(errs, fmt.Errorf("identity: fill the persons of household %s: %w", t.sc.HouseholdID, err))
			continue
		}
		if added > 0 || married {
			rel := "none"
			if married {
				rel = port.RelationshipMarried
			}
			s.logger.InfoContext(ctx, "identity: household persons filled", "household_id", t.sc.HouseholdID,
				"persons", added, "relationship", rel)
		}
	}
	return errors.Join(errs...)
}

// fillHouseholdPersons adds an adult person for every login of sc's household without one, in sc, and
// with marry the migrated marriage of the household's two persons when the household had no person
// before this transaction. It reports how many persons it added and whether it added the relationship.
func (s *Service) fillHouseholdPersons(ctx context.Context, sc scope.Scope, marry bool) (int, bool, error) {
	added, married := 0, false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		added, married = 0, false
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, personsLock+sc.HouseholdID.String()); err != nil {
			return err
		}
		var visible bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM household_persons WHERE household_id = $1)`,
			sc.HouseholdID).Scan(&visible); err != nil {
			return err
		}
		// RLS: the household's users only; a person the caller cannot see (another member's private
		// one) keeps its login from a second person through the unique user_id.
		rows, err := tx.Query(ctx, `SELECT u.id, u.email, u.display_name, p.id FROM users u
			LEFT JOIN household_persons p ON p.user_id = u.id
			WHERE u.household_id = $1 ORDER BY u.created_at, u.id`, sc.HouseholdID)
		if err != nil {
			return err
		}
		type login struct {
			id          uuid.UUID
			email, name string
			person      *uuid.UUID
		}
		logins, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (login, error) {
			var l login
			err := r.Scan(&l.id, &l.email, &l.name, &l.person)
			return l, err
		})
		if err != nil {
			return err
		}
		persons := make([]uuid.UUID, len(logins))
		for i, l := range logins {
			if l.person != nil {
				persons[i] = *l.person
				continue
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO household_persons (owner_id, household_id, user_id, kind, display_name)
				VALUES ($1, $2, $3, 'adult', $4) ON CONFLICT (user_id) DO NOTHING RETURNING id`,
				sc.UserID, sc.HouseholdID, l.id, personName(l.name, l.email, i+1)).Scan(&id)
			if errors.Is(err, pgx.ErrNoRows) {
				continue // a person this scope cannot see has the login already
			}
			if err != nil {
				return fmt.Errorf("person of member %d: %w", i+1, err)
			}
			persons[i] = id
			added++
		}
		if !marry || visible || len(logins) != 2 || persons[0] == uuid.Nil || persons[1] == uuid.Nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind, source)
			VALUES ($1, $2, $3, $4, 'married', 'migrated')`, sc.UserID, sc.HouseholdID, persons[0], persons[1]); err != nil {
			return fmt.Errorf("migrated relationship: %w", err)
		}
		married = true
		return nil
	})
	return added, married, err
}

// personName is the stored name of a login's person: the member's display name, else the part of the
// address before the @, else "Member n"; at most MaxDisplayName runes. Readers show the member's display
// name while it has one.
func personName(display, email string, n int) string {
	name := strings.TrimSpace(display)
	if name == "" {
		local, _, _ := strings.Cut(strings.TrimSpace(email), "@")
		name = strings.TrimSpace(local)
	}
	if name == "" {
		name = fmt.Sprintf("Member %d", n)
	}
	return truncateRunes(name, MaxDisplayName)
}

// cleanConfirmations checks the confirmations of a HouseholdPatch.
func cleanConfirmations(in []RelationshipConfirmation) ([]RelationshipConfirmation, []FieldError) {
	const field = "confirm_relationships"
	if len(in) > MaxConfirmations {
		return nil, []FieldError{{Field: field, Message: fmt.Sprintf("must hold at most %d confirmations", MaxConfirmations)}}
	}
	var fields []FieldError
	seen := map[uuid.UUID]bool{}
	out := make([]RelationshipConfirmation, 0, len(in))
	for i, c := range in {
		at := fmt.Sprintf("%s[%d]", field, i)
		switch {
		case c.ID == uuid.Nil:
			fields = append(fields, FieldError{Field: at + ".id", Message: "must name a relationship"})
		case seen[c.ID]:
			fields = append(fields, FieldError{Field: at + ".id", Message: "names a relationship twice"})
		}
		seen[c.ID] = true
		if c.Kind != nil {
			k := strings.TrimSpace(*c.Kind)
			if !slices.Contains(partnershipKinds, k) {
				fields = append(fields, FieldError{Field: at + ".kind", Message: "must be married, registered_partner or cohabiting"})
			}
			c.Kind = &k
		}
		if c.ValidFrom != nil {
			d := dateOnly(*c.ValidFrom)
			if d.Before(time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)) {
				fields = append(fields, FieldError{Field: at + ".valid_from", Message: "must be a date from 1900 on"})
			}
			c.ValidFrom = &d
		}
		out = append(out, c)
	}
	if len(fields) > 0 {
		return nil, fields
	}
	return out, nil
}

// confirmRelationships confirms cs in tx as the caller of sc and reports whether any relationship
// changed. A relationship already confirmed is confirmed again only when the call corrects it; the kind of
// a parent_of relationship never changes. Every member of the household may confirm.
func (s *Service) confirmRelationships(ctx context.Context, tx pgx.Tx, sc scope.Scope, cs []RelationshipConfirmation) (bool, error) {
	changed := false
	for i, c := range cs {
		at := fmt.Sprintf("confirm_relationships[%d]", i)
		var kind string
		var from *time.Time
		var confirmed bool
		err := tx.QueryRow(ctx, `SELECT kind, valid_from, confirmed_at IS NOT NULL FROM household_relationships
			WHERE id = $1 AND household_id = $2 FOR UPDATE`, c.ID, sc.HouseholdID).Scan(&kind, &from, &confirmed)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, &ValidationError{Fields: []FieldError{{Field: at + ".id", Message: "is not a relationship of the household"}}}
		}
		if err != nil {
			return false, err
		}
		next, nextFrom := kind, utcDate(from)
		if c.Kind != nil {
			if !slices.Contains(partnershipKinds, kind) {
				return false, &ValidationError{Fields: []FieldError{{Field: at + ".kind", Message: "only a couple's relationship changes its kind"}}}
			}
			next = *c.Kind
		}
		if c.ValidFrom != nil {
			nextFrom = c.ValidFrom
		}
		same := next == kind && ((nextFrom == nil) == (from == nil)) && (nextFrom == nil || nextFrom.Equal(dateOnly(*from)))
		if confirmed && same {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE household_relationships SET kind = $2, valid_from = $3, confirmed_at = now(),
			confirmed_by = $4 WHERE id = $1`, c.ID, next, nextFrom, sc.UserID); err != nil {
			return false, err
		}
		changed = true
		s.logger.InfoContext(ctx, "identity: relationship confirmed", "household_id", sc.HouseholdID,
			"relationship_id", c.ID, "kind", next, "corrected", next != kind)
	}
	return changed, nil
}
