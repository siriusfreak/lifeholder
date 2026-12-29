package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Household administration of persons and relationships (ADR 0008 §1; owner decisions 12 and 21). It sits with
// the invites because it follows the same rule: what binds another member is theirs to decide too.
//
//   - Persons without a login (children, a supported parent) are any member's to add and edit, as the other
//     household rows of persons are. A person's login is identity's: bound when the start's fill or an invite's
//     acceptance writes the person, never set, changed or removed by a member (the database's login guard holds
//     the same rule), and a person with a login is never private. A login's name is the member's own profile.
//   - A relationship that binds another member, because a person of it is another member's login, is a plan the
//     other member approves (KindRelationship): entering one, or correcting one that is confirmed. The migrated
//     relationship that waits for its one-time confirmation stays any member's to confirm or correct alone
//     (HouseholdPatch.ConfirmRelationships, owner decision 10). A relationship between the caller and persons
//     without a login, or between two such persons, is written at once.

// KindRelationship is the action kind of a relationship change that another member approves.
const KindRelationship = "identity.relationship"

// PersonInput is a new person without a login.
type PersonInput struct {
	// Kind is port.PersonAdult or port.PersonChild.
	Kind        string
	DisplayName string
	BirthDate   *time.Time
}

// PersonPatch changes a person; nil fields stay. A login's person takes only BirthDate.
type PersonPatch struct {
	DisplayName    *string
	Kind           *string
	BirthDate      *time.Time
	ClearBirthDate bool
}

// RelationshipInput enters a relationship (ID uuid.Nil) or corrects one (its ID; PersonA and PersonB then stay
// the stored ones and may be left out).
type RelationshipInput struct {
	ID               uuid.UUID
	PersonA, PersonB uuid.UUID
	Kind             string
	ValidFrom        *time.Time
	ValidTo          *time.Time
}

// RelationshipResult is what SaveRelationship did: Me after a change written at once, or the plan that waits
// for the other member.
type RelationshipResult struct {
	Me   Me
	Plan *actions.Planned
}

var (
	minBirthDate   = time.Date(1900, time.January, 1, 0, 0, 0, 0, time.UTC)
	personKinds    = []string{port.PersonAdult, port.PersonChild}
	relationKinds  = []string{port.RelationshipMarried, port.RelationshipRegisteredPartner, port.RelationshipCohabiting, port.RelationshipParentOf}
	errLoginPerson = &ValidationError{Fields: []FieldError{{Field: "id",
		Message: "is the person of a login: its name is the member's own and it is an adult"}}}
)

func cleanName(field, n string) (string, []FieldError) {
	n = strings.TrimSpace(n)
	if n == "" || utf8.RuneCountInString(n) > MaxDisplayName {
		return n, []FieldError{{Field: field, Message: fmt.Sprintf("must be 1 to %d characters", MaxDisplayName)}}
	}
	return n, nil
}

func (s *Service) cleanBirthDate(d *time.Time) (*time.Time, []FieldError) {
	if d == nil {
		return nil, nil
	}
	v := dateOnly(*d)
	if v.Before(minBirthDate) || v.After(dateOnly(s.clock.Now())) {
		return nil, []FieldError{{Field: "birth_date", Message: "must be a date from 1900 to today"}}
	}
	return &v, nil
}

// AddPerson adds a person without a login to the caller's household (any member).
func (s *Service) AddPerson(ctx context.Context, sc scope.Scope, in PersonInput) (Me, error) {
	name, fields := cleanName("display_name", in.DisplayName)
	kind := strings.TrimSpace(in.Kind)
	if !slices.Contains(personKinds, kind) {
		fields = append(fields, FieldError{Field: "kind", Message: "must be adult or child"})
	}
	birth, errs := s.cleanBirthDate(in.BirthDate)
	if fields = append(fields, errs...); len(fields) > 0 {
		return Me{}, &ValidationError{Fields: fields}
	}
	return s.personsTx(ctx, sc, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO household_persons (owner_id, household_id, kind, display_name, birth_date)
			VALUES ($1, $2, $3, $4, $5) RETURNING id`, sc.UserID, sc.HouseholdID, kind, name, birth).Scan(&id); err != nil {
			return err
		}
		s.logger.InfoContext(ctx, "identity: person added", "household_id", sc.HouseholdID, "person_id", id, "kind", kind)
		return nil
	})
}

// UpdatePerson changes a person of the household (any member). A login's person takes only its birth date; its
// login, kind and visibility never change. Another member's birth date is that member's (owner decision 23): the
// change is a plan they approve (KindBirthDate, persons_birthdate.go), which the caller approves with this call;
// the same date again is a no-op.
func (s *Service) UpdatePerson(ctx context.Context, sc scope.Scope, id uuid.UUID, p PersonPatch) (PersonResult, error) {
	var plan *birthDatePlan
	me, err := s.updatePerson(ctx, sc, id, p, &plan)
	if err != nil || plan == nil {
		return PersonResult{Me: me}, err
	}
	return s.proposeBirthDate(ctx, sc, *plan)
}

// updatePerson is UpdatePerson's write; a birth date of another member's person sets *plan and writes nothing.
func (s *Service) updatePerson(ctx context.Context, sc scope.Scope, id uuid.UUID, p PersonPatch, plan **birthDatePlan) (Me, error) {
	var fields []FieldError
	var name, kind *string
	if p.DisplayName != nil {
		n, errs := cleanName("display_name", *p.DisplayName)
		fields, name = append(fields, errs...), &n
	}
	if p.Kind != nil {
		k := strings.TrimSpace(*p.Kind)
		if !slices.Contains(personKinds, k) {
			fields = append(fields, FieldError{Field: "kind", Message: "must be adult or child"})
		}
		kind = &k
	}
	birth, errs := s.cleanBirthDate(p.BirthDate)
	if p.ClearBirthDate && p.BirthDate != nil {
		errs = append(errs, FieldError{Field: "birth_date", Message: "is cleared or set, not both"})
	}
	if fields = append(fields, errs...); len(fields) > 0 {
		return Me{}, &ValidationError{Fields: fields}
	}
	me, err := s.personsTx(ctx, sc, func(tx pgx.Tx) error {
		var user *uuid.UUID
		var curKind string
		var curBirth *time.Time
		err := tx.QueryRow(ctx, `SELECT user_id, kind, birth_date FROM household_persons WHERE id = $1 AND household_id = $2
			FOR UPDATE`, id, sc.HouseholdID).Scan(&user, &curKind, &curBirth)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if user != nil && (name != nil || (kind != nil && *kind != curKind)) {
			return errLoginPerson
		}
		if user != nil && *user != sc.UserID && (birth != nil || p.ClearBirthDate) {
			next := birth
			if p.ClearBirthDate {
				next = nil
			}
			if sameBirthDate(next, curBirth) {
				return errNoChange
			}
			*plan = &birthDatePlan{PersonID: id, BirthDate: birthDateText(next), Approver: *user}
			return errNoChange
		}
		if kind != nil && *kind == port.PersonChild && curKind != port.PersonChild {
			if err := refuseChildPartner(ctx, tx, id); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `UPDATE household_persons SET display_name = COALESCE($2, display_name), kind = COALESCE($3, kind),
			birth_date = CASE WHEN $5 THEN NULL ELSE COALESCE($4, birth_date) END WHERE id = $1`,
			id, name, kind, birth, p.ClearBirthDate)
		return err
	})
	if errors.Is(err, errNoChange) {
		if *plan != nil {
			return Me{}, nil
		}
		return s.Me(ctx, sc)
	}
	return me, err
}

// errNoChange ends updatePerson's transaction without a write (and without the event).
var errNoChange = errors.New("identity: no change")

// sameBirthDate compares two dates (nil is none).
func sameBirthDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return dateOnly(*a).Equal(dateOnly(*b))
}

// refuseChildPartner refuses to make person a child while it is a party of a couple's relationship.
func refuseChildPartner(ctx context.Context, tx pgx.Tx, person uuid.UUID) error {
	var couple bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM household_relationships WHERE kind <> 'parent_of'
		AND $1 IN (person_a, person_b))`, person).Scan(&couple); err != nil {
		return err
	}
	if couple {
		return &ValidationError{Fields: []FieldError{{Field: "kind", Message: "a partner in a relationship is an adult"}}}
	}
	return nil
}

// RemovePerson removes a person without a login who is in no relationship. The member who added the person
// removes it (the rows are theirs to delete); a login's person is never removed.
func (s *Service) RemovePerson(ctx context.Context, sc scope.Scope, id uuid.UUID) (Me, error) {
	return s.personsTx(ctx, sc, func(tx pgx.Tx) error {
		var user *uuid.UUID
		var owner uuid.UUID
		var related bool
		err := tx.QueryRow(ctx, `SELECT user_id, owner_id, EXISTS (SELECT 1 FROM household_relationships r
				WHERE p.id IN (r.person_a, r.person_b))
			FROM household_persons p WHERE id = $1 AND household_id = $2`, id, sc.HouseholdID).Scan(&user, &owner, &related)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case user != nil:
			return &ValidationError{Fields: []FieldError{{Field: "id", Message: "is the person of a login and stays"}}}
		case related:
			return &ValidationError{Fields: []FieldError{{Field: "id", Message: "is in a relationship: end it first"}}}
		case owner != sc.UserID:
			return ErrOwnerOnly
		}
		_, err = tx.Exec(ctx, `DELETE FROM household_persons WHERE id = $1 AND owner_id = $2`, id, sc.UserID)
		return err
	})
}

// personsTx runs fn in the caller's scope, publishes identity.household_updated {persons: changed} and answers
// Me after it.
func (s *Service) personsTx(ctx context.Context, sc scope.Scope, fn func(pgx.Tx) error) (Me, error) {
	if fromAgent(ctx) {
		return Me{}, fmt.Errorf("%w: an agent does not change the household's persons", actions.ErrForbidden)
	}
	var me Me
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := fn(tx); err != nil {
			return err
		}
		if err := s.publishHousehold(ctx, tx, sc, map[string]string{port.PayloadPersons: port.SettingsChanged}); err != nil {
			return err
		}
		var err error
		me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	return me, err
}

// relationshipPlan is the params (and, with HouseholdID, the preview) of a relationship change.
type relationshipPlan struct {
	// RelationshipID is the relationship corrected; NewID the one entered (exactly one is set).
	RelationshipID uuid.UUID  `json:"relationship_id,omitzero"`
	NewID          uuid.UUID  `json:"new_id,omitzero"`
	PersonA        uuid.UUID  `json:"person_a"`
	PersonB        uuid.UUID  `json:"person_b"`
	Kind           string     `json:"kind"`
	ValidFrom      *time.Time `json:"valid_from"`
	ValidTo        *time.Time `json:"valid_to"`
	// Approver is the other member the change binds: the login of the relationship's other person.
	Approver uuid.UUID `json:"approver"`
}

// SaveRelationship enters or corrects a relationship of the caller's household. When a person of it is another
// member's login, the change is that member's to approve (owner decision 21): a plan (KindRelationship) the
// caller approves with this call and the other member decides; the caller must then be the relationship's
// other person, so a change never binds two other members. Otherwise it is written at once. A migrated
// relationship that waits for its one-time confirmation is confirmed with the correction alone.
func (s *Service) SaveRelationship(ctx context.Context, sc scope.Scope, in RelationshipInput) (RelationshipResult, error) {
	if fromAgent(ctx) {
		return RelationshipResult{}, fmt.Errorf("%w: an agent does not change relationships", actions.ErrForbidden)
	}
	plan, fields := cleanRelationship(in)
	if len(fields) > 0 {
		return RelationshipResult{}, &ValidationError{Fields: fields}
	}
	var out RelationshipResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var pending bool
		var err error
		if plan, pending, err = resolveRelationship(ctx, tx, sc, plan); err != nil {
			return err
		}
		if plan.Approver != uuid.Nil && !pending {
			return nil // a plan, made below
		}
		if err := writeRelationship(ctx, tx, sc, plan); err != nil {
			return err
		}
		if err := s.publishHousehold(ctx, tx, sc, map[string]string{port.PayloadPersons: port.SettingsChanged}); err != nil {
			return err
		}
		out.Me, err = s.loadMe(ctx, tx, sc)
		return err
	})
	if err != nil || out.Me.ID != uuid.Nil {
		return out, err
	}
	planner := s.plannerNow()
	if planner == nil {
		return RelationshipResult{}, ErrPlannerMissing
	}
	params, err := json.Marshal(plan)
	if err != nil {
		return RelationshipResult{}, err
	}
	planned, err := planner.Plan(ctx, sc, actions.NewProposal{Kind: KindRelationship, Params: params, Origin: actions.OriginUser})
	if err != nil {
		return RelationshipResult{}, err
	}
	if planned.Risk != actions.RiskC3 || !planned.Shared {
		return RelationshipResult{}, fmt.Errorf("identity: a relationship plan is %s, shared=%v", planned.Risk, planned.Shared)
	}
	if planned.Proposal, err = planner.Approve(ctx, sc, planned.ID); err != nil {
		return RelationshipResult{}, fmt.Errorf("identity: approve the relationship plan %s: %w", planned.ID, err)
	}
	s.logger.InfoContext(ctx, "identity: relationship change planned", "household_id", sc.HouseholdID, "proposal_id", planned.ID)
	if out.Me, err = s.Me(ctx, sc); err != nil {
		return RelationshipResult{}, err
	}
	out.Plan = &planned
	return out, nil
}

// cleanRelationship checks in's shape.
func cleanRelationship(in RelationshipInput) (relationshipPlan, []FieldError) {
	var fields []FieldError
	p := relationshipPlan{RelationshipID: in.ID, PersonA: in.PersonA, PersonB: in.PersonB, Kind: strings.TrimSpace(in.Kind)}
	if !slices.Contains(relationKinds, p.Kind) {
		fields = append(fields, FieldError{Field: "kind", Message: "must be married, registered_partner, cohabiting or parent_of"})
	}
	if in.ID == uuid.Nil {
		if p.PersonA == uuid.Nil || p.PersonB == uuid.Nil || p.PersonA == p.PersonB {
			fields = append(fields, FieldError{Field: "person_id", Message: "must name two different persons of the household"})
		}
		p.NewID = uuid.New()
	}
	for _, d := range []struct {
		field string
		in    *time.Time
		out   **time.Time
	}{{"valid_from", in.ValidFrom, &p.ValidFrom}, {"valid_to", in.ValidTo, &p.ValidTo}} {
		if d.in == nil {
			continue
		}
		v := dateOnly(*d.in)
		if v.Before(minBirthDate) {
			fields = append(fields, FieldError{Field: d.field, Message: "must be a date from 1900 on"})
		}
		*d.out = &v
	}
	if p.ValidFrom != nil && p.ValidTo != nil && p.ValidTo.Before(*p.ValidFrom) {
		fields = append(fields, FieldError{Field: "valid_to", Message: "must not be before valid_from"})
	}
	return p, fields
}

// resolveRelationship completes p in tx: the stored persons of a corrected relationship, the persons' kinds
// checked against the kind, and the other member the change binds (Approver). pending reports a migrated
// relationship that waits for its one-time confirmation (corrected alone).
func resolveRelationship(ctx context.Context, tx pgx.Tx, sc scope.Scope, p relationshipPlan) (relationshipPlan, bool, error) {
	pending := false
	if p.RelationshipID != uuid.Nil {
		var source string
		var confirmed bool
		err := tx.QueryRow(ctx, `SELECT person_a, person_b, source, confirmed_at IS NOT NULL FROM household_relationships
			WHERE id = $1 AND household_id = $2 FOR UPDATE`, p.RelationshipID, sc.HouseholdID).
			Scan(&p.PersonA, &p.PersonB, &source, &confirmed)
		if errors.Is(err, pgx.ErrNoRows) {
			return p, false, ErrNotFound
		}
		if err != nil {
			return p, false, err
		}
		pending = source == port.SourceMigrated && !confirmed
	}
	type person struct {
		kind string
		user *uuid.UUID
	}
	persons := map[uuid.UUID]person{}
	rows, err := tx.Query(ctx, `SELECT id, kind, user_id FROM household_persons WHERE household_id = $1 AND id IN ($2, $3)`,
		sc.HouseholdID, p.PersonA, p.PersonB)
	if err != nil {
		return p, false, err
	}
	for rows.Next() {
		var id uuid.UUID
		var x person
		if err := rows.Scan(&id, &x.kind, &x.user); err != nil {
			rows.Close()
			return p, false, err
		}
		persons[id] = x
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return p, false, err
	}
	a, okA := persons[p.PersonA]
	b, okB := persons[p.PersonB]
	if !okA || !okB {
		return p, false, &ValidationError{Fields: []FieldError{{Field: "person_id", Message: "must name two persons of the household"}}}
	}
	switch {
	case p.Kind == port.RelationshipParentOf && a.kind != port.PersonAdult:
		return p, false, &ValidationError{Fields: []FieldError{{Field: "person_id", Message: "a parent is an adult"}}}
	case p.Kind != port.RelationshipParentOf && (a.kind != port.PersonAdult || b.kind != port.PersonAdult):
		return p, false, &ValidationError{Fields: []FieldError{{Field: "kind", Message: "a couple's relationship is between two adults"}}}
	}
	var others []uuid.UUID
	mine := false
	for _, x := range []person{a, b} {
		switch {
		case x.user == nil:
		case *x.user == sc.UserID:
			mine = true
		default:
			others = append(others, *x.user)
		}
	}
	if len(others) == 2 || (len(others) == 1 && !mine) {
		return p, false, &ValidationError{Fields: []FieldError{{Field: "person_id",
			Message: "binds another member: only one of its two persons proposes it to the other"}}}
	}
	if len(others) == 1 {
		p.Approver = others[0]
	}
	return p, pending, nil
}

// writeRelationship enters or corrects the relationship of p in tx as the caller of sc, confirmed by them: the
// other member approved it, or it binds nobody else.
func writeRelationship(ctx context.Context, tx pgx.Tx, sc scope.Scope, p relationshipPlan) error {
	if p.RelationshipID == uuid.Nil {
		_, err := tx.Exec(ctx, `INSERT INTO household_relationships (id, owner_id, household_id, person_a, person_b, kind,
			valid_from, valid_to, source, confirmed_at, confirmed_by) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'user', now(), $2)`,
			p.NewID, sc.UserID, sc.HouseholdID, p.PersonA, p.PersonB, p.Kind, p.ValidFrom, p.ValidTo)
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE household_relationships SET kind = $2, valid_from = $3, valid_to = $4, confirmed_at = now(),
		confirmed_by = $5 WHERE id = $1 AND household_id = $6`, p.RelationshipID, p.Kind, p.ValidFrom, p.ValidTo, sc.UserID, sc.HouseholdID)
	if err == nil && tag.RowsAffected() != 1 {
		err = ErrNotFound
	}
	return err
}

// refuseConfirmedCorrections refuses, in tx, confirmations of HouseholdPatch.ConfirmRelationships that correct a
// relationship which is confirmed already and binds another member: that is SaveRelationship's plan (owner
// decision 21). It also refuses a member who is not a person of a relationship that binds other members to
// confirm or correct it, as SaveRelationship does ("only one of its two persons proposes it"): in a household of
// more than two a third member would otherwise settle a couple's migrated relationship for them. Confirming the
// migrated relationship as one of its persons, or correcting one that binds nobody else, stays open.
func refuseConfirmedCorrections(ctx context.Context, tx pgx.Tx, sc scope.Scope, cs []RelationshipConfirmation) error {
	for i, c := range cs {
		var kind string
		var from *time.Time
		var confirmed, binds, mine bool
		err := tx.QueryRow(ctx, `SELECT r.kind, r.valid_from, r.confirmed_at IS NOT NULL,
				EXISTS (SELECT 1 FROM household_persons p WHERE p.id IN (r.person_a, r.person_b)
					AND p.user_id IS NOT NULL AND p.user_id <> $3),
				EXISTS (SELECT 1 FROM household_persons p WHERE p.id IN (r.person_a, r.person_b) AND p.user_id = $3)
			FROM household_relationships r WHERE r.id = $1 AND r.household_id = $2`, c.ID, sc.HouseholdID, sc.UserID).
			Scan(&kind, &from, &confirmed, &binds, &mine)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // confirmRelationships names it
		}
		if err != nil {
			return err
		}
		changes := (c.Kind != nil && *c.Kind != kind) ||
			(c.ValidFrom != nil && (from == nil || !dateOnly(*from).Equal(dateOnly(*c.ValidFrom))))
		field := fmt.Sprintf("confirm_relationships[%d].id", i)
		switch {
		case binds && !mine && (changes || !confirmed):
			return &ValidationError{Fields: []FieldError{{Field: field,
				Message: "binds other members: only a person of the relationship confirms or corrects it"}}}
		case confirmed && binds && changes:
			return &ValidationError{Fields: []FieldError{{Field: field,
				Message: "is confirmed and binds another member: a correction is a plan the other member approves (SaveRelationship)"}}}
		}
	}
	return nil
}

// RelationshipAction writes a relationship change the other member approved (KindRelationship). Plans of it
// come from SaveRelationship only; the action refuses one the other member did not approve themselves, which a
// household of more than two members' quorum alone would not guarantee.
type RelationshipAction struct{ svc *Service }

var (
	_ actions.Action      = RelationshipAction{}
	_ actions.Differ      = RelationshipAction{}
	_ actions.DiffSpecer  = RelationshipAction{}
	_ actions.DryRunner   = RelationshipAction{}
	_ actions.RiskClasser = RelationshipAction{}
)

// Kind implements actions.Action.
func (RelationshipAction) Kind() string { return KindRelationship }

// BaseRisk implements actions.RiskClasser: it binds another member (a tax system derives units from it).
func (RelationshipAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DryRunSafe implements actions.DryRunner.
func (RelationshipAction) DryRunSafe() {}

// External says to the rule engine that household rules may not use it.
func (RelationshipAction) External() bool { return true }

var relationshipPlanSchema = json.RawMessage(`{"type":"object","additionalProperties":false,
	"required":["person_a","person_b","kind","valid_from","valid_to","approver"],
	"properties":{"relationship_id":{"type":"string","format":"uuid"},"new_id":{"type":"string","format":"uuid"},
	"person_a":{"type":"string","format":"uuid"},"person_b":{"type":"string","format":"uuid"},
	"kind":{"type":"string","enum":["married","registered_partner","cohabiting","parent_of"]},
	"valid_from":{"type":["string","null"]},"valid_to":{"type":["string","null"]},
	"approver":{"type":"string","format":"uuid"}}}`)

// ParamsSchema implements actions.Action.
func (RelationshipAction) ParamsSchema() json.RawMessage { return relationshipPlanSchema }

// relationshipChange is the result (and preview) of the action.
type relationshipChange struct {
	relationshipPlan
	HouseholdID uuid.UUID `json:"household_id"`
	Before      string    `json:"before"`
}

// Diff implements actions.Differ: one row on the household's record, shared.
func (RelationshipAction) Diff(params, preview json.RawMessage) ([]actions.DiffRow, error) {
	var ch relationshipChange
	if len(preview) > 0 {
		var res struct{ Changes []relationshipChange }
		if err := json.Unmarshal(preview, &res); err != nil {
			return nil, err
		}
		if len(res.Changes) != 1 {
			return nil, errors.New("identity: relationship preview: one change expected")
		}
		ch = res.Changes[0]
	} else if err := json.Unmarshal(params, &ch.relationshipPlan); err != nil {
		return nil, err
	}
	id := ""
	if ch.HouseholdID != uuid.Nil {
		id = ch.HouseholdID.String()
	}
	after := ch.Kind
	if ch.ValidFrom != nil {
		after += " " + ch.ValidFrom.Format(time.DateOnly) + "…"
	}
	if ch.ValidTo != nil {
		if ch.ValidFrom == nil {
			after += " …"
		}
		after += ch.ValidTo.Format(time.DateOnly)
	}
	return []actions.DiffRow{{Entity: "household", ID: id, Field: "relationship", Before: ch.Before, After: after,
		Reason: "relationship", Shared: true}}, nil
}

// DiffSpec implements actions.DiffSpecer.
func (RelationshipAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "household", Field: "relationship"}
}

// Execute implements actions.Action: the dry run checks and reports; the approved plan writes the change in
// its author's scope, once the member it binds approved it.
func (a RelationshipAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p relationshipPlan
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: relationship: %v", actions.ErrInvalid, err)
	}
	want := p
	in := RelationshipInput{ID: p.RelationshipID, PersonA: p.PersonA, PersonB: p.PersonB, Kind: p.Kind, ValidFrom: p.ValidFrom,
		ValidTo: p.ValidTo}
	clean, fields := cleanRelationship(in)
	if len(fields) > 0 || (p.RelationshipID == uuid.Nil) == (p.NewID == uuid.Nil) {
		return nil, fmt.Errorf("%w: relationship: the plan's change is not valid", actions.ErrInvalid)
	}
	clean.NewID = p.NewID
	resolved, _, err := resolveRelationship(ctx, run.Tx, run.Scope, clean)
	if err != nil {
		if errors.As(err, new(*ValidationError)) || errors.Is(err, ErrNotFound) {
			return nil, river.JobCancel(fmt.Errorf("%w: %v", actions.ErrConflict, err))
		}
		return nil, err
	}
	if resolved.Approver != want.Approver || resolved.PersonA != want.PersonA || resolved.PersonB != want.PersonB {
		return nil, river.JobCancel(fmt.Errorf("%w: the relationship's persons changed since the plan", actions.ErrConflict))
	}
	before := ""
	if p.RelationshipID != uuid.Nil {
		if err := run.Tx.QueryRow(ctx, `SELECT kind FROM household_relationships WHERE id = $1`, p.RelationshipID).Scan(&before); err != nil {
			return nil, err
		}
	}
	res, err := json.Marshal(map[string]any{"changes": []relationshipChange{{relationshipPlan: want,
		HouseholdID: run.Scope.HouseholdID, Before: before}}})
	if err != nil {
		return nil, err
	}
	approved, err := planApproved(ctx, run.Tx, run.ProposalID, KindRelationship)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil // the dry run of the plan being made
	}
	if err != nil {
		return nil, err
	}
	var byOther bool
	if approved && want.Approver != uuid.Nil {
		if err := run.Tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_reactions WHERE proposal_id = $1 AND owner_id = $2
			AND kind = 'approval')`, run.ProposalID, want.Approver).Scan(&byOther); err != nil {
			return nil, err
		}
	}
	if !approved || !byOther {
		return nil, river.JobCancel(fmt.Errorf("%w: a relationship that binds another member changes only with that member's approval",
			actions.ErrForbidden))
	}
	if err := writeRelationship(ctx, run.Tx, run.Scope, want); err != nil {
		return nil, err
	}
	a.svc.logger.InfoContext(ctx, "identity: relationship change approved and written", "household_id", run.Scope.HouseholdID,
		"proposal_id", run.ProposalID)
	return res, a.svc.publishHousehold(ctx, run.Tx, run.Scope, map[string]string{port.PayloadPersons: port.SettingsChanged})
}

// Revert implements actions.Action: never; a relationship is corrected again instead (SaveRelationship).
func (RelationshipAction) Revert(context.Context, actions.Run, json.RawMessage) error {
	return fmt.Errorf("%w: a relationship change is not reverted; correct it again instead", actions.ErrConflict)
}
