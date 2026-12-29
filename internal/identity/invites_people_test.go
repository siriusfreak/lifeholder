package identity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
)

// Persons without a login are any member's; a person's login is identity's, in Go and in the database (ADR 0008
// §1, review notes of wave 2).
func TestPersonEditingKeepsTheLogin(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 2, 0)
	a, b := h.Adults[0], h.Adults[1]
	birth := time.Date(2019, 5, 4, 0, 0, 0, 0, time.UTC)
	me, err := e.svc.AddPerson(ctx, b, PersonInput{Kind: port.PersonChild, DisplayName: " Kid ", BirthDate: &birth})
	if err != nil {
		t.Fatal(err)
	}
	if len(me.Household.Persons) != 3 {
		t.Fatalf("persons %+v", me.Household.Persons)
	}
	kid := me.Household.Persons[2]
	if kid.Kind != port.PersonChild || kid.DisplayName != "Kid" || kid.UserID != uuid.Nil || !kid.BirthDate.Equal(birth) {
		t.Fatalf("child %+v", kid)
	}
	if _, err := e.svc.AddPerson(ctx, a, PersonInput{Kind: "pet", DisplayName: "Rex"}); !isField(err, "kind") {
		t.Fatalf("a kind: %v", err)
	}
	future := e.clock.Now().AddDate(0, 0, 2)
	if _, err := e.svc.AddPerson(ctx, a, PersonInput{Kind: port.PersonChild, DisplayName: "X", BirthDate: &future}); !isField(err, "birth_date") {
		t.Fatalf("a birth date in the future: %v", err)
	}
	// Any member edits the household's persons; a login's person takes only its birth date.
	name := "Kiddo"
	res, err := e.svc.UpdatePerson(ctx, a, kid.ID, PersonPatch{DisplayName: &name, ClearBirthDate: true})
	if err != nil || res.Plan != nil {
		t.Fatal(res.Plan, err)
	}
	me = res.Me
	if p, _ := (port.People{Persons: me.Household.Persons}).Person(kid.ID); p.DisplayName != "Kiddo" || p.BirthDate != nil {
		t.Fatalf("edited %+v", p)
	}
	if _, err := e.svc.UpdatePerson(ctx, a, h.AdultPersons[1], PersonPatch{DisplayName: &name}); !isField(err, "id") {
		t.Fatalf("rename a login's person: %v", err)
	}
	child := port.PersonChild
	if _, err := e.svc.UpdatePerson(ctx, a, h.AdultPersons[1], PersonPatch{Kind: &child}); !isField(err, "id") {
		t.Fatalf("make a login a child: %v", err)
	}
	if res, err := e.svc.UpdatePerson(ctx, b, h.AdultPersons[1], PersonPatch{BirthDate: &birth}); err != nil || res.Plan != nil {
		t.Fatalf("one's own birth date: %+v %v", res.Plan, err)
	}
	// The database refuses to bind, move or unbind a login, and a private person with one.
	for _, q := range []struct {
		sql string
		id  uuid.UUID
	}{
		{`UPDATE household_persons SET user_id = NULL WHERE id = $1`, h.AdultPersons[1]},
		{`UPDATE household_persons SET user_id = '` + a.UserID.String() + `' WHERE id = $1`, kid.ID},
	} {
		err := e.d.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q.sql, q.id)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "never changes") {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	err = e.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE household_persons SET visibility = 'private' WHERE id = $1`, h.AdultPersons[0])
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "visible to the household") {
		t.Fatalf("hide a login's person: %v", err)
	}
	// Nor does it let the member whose row a login's person is delete it (RLS would: the seed writes each
	// login's person in that login's scope, the start's fill all of them in the owner-role member's).
	err = e.d.InScope(ctx, b, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM household_persons WHERE id = $1`, h.AdultPersons[1])
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "of a login stays") {
		t.Fatalf("delete a login's person: %v", err)
	}
	// Only the member who added a person removes it, a login's person never.
	if _, err := e.svc.RemovePerson(ctx, a, kid.ID); !errors.Is(err, ErrOwnerOnly) {
		t.Fatalf("remove another member's person: %v", err)
	}
	if _, err := e.svc.RemovePerson(ctx, a, h.AdultPersons[1]); !isField(err, "id") {
		t.Fatalf("remove a login's person: %v", err)
	}
	if me, err = e.svc.RemovePerson(ctx, b, kid.ID); err != nil || len(me.Household.Persons) != 2 {
		t.Fatalf("remove: %+v %v", me.Household.Persons, err)
	}
}

// A relationship that binds another member is theirs to approve (owner decision 21); one that binds nobody
// else is written at once.
func TestRelationshipsThatBindAnotherMember(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 2, 1)
	a, b := h.Adults[0], h.Adults[1]
	pa, pb, kid := h.AdultPersons[0], h.AdultPersons[1], h.Children[0]

	// A parent of a child: written at once, confirmed by its author.
	res, err := e.svc.SaveRelationship(ctx, a, RelationshipInput{PersonA: pa, PersonB: kid, Kind: port.RelationshipParentOf})
	if err != nil || res.Plan != nil || len(res.Me.Household.Relationships) != 1 {
		t.Fatalf("parent: %+v %v", res, err)
	}
	if r := res.Me.Household.Relationships[0]; r.Source != port.SourceUser || r.ConfirmedBy != a.UserID || r.Kind != port.RelationshipParentOf {
		t.Fatalf("relationship %+v", r)
	}
	// B's parenthood is B's: A may not state it, and a child is no partner.
	if _, err := e.svc.SaveRelationship(ctx, a, RelationshipInput{PersonA: pb, PersonB: kid, Kind: port.RelationshipParentOf}); !isField(err, "person_id") {
		t.Fatalf("A states B's parenthood: %v", err)
	}
	if _, err := e.svc.SaveRelationship(ctx, a, RelationshipInput{PersonA: pa, PersonB: kid, Kind: port.RelationshipMarried}); !isField(err, "kind") {
		t.Fatalf("married to a child: %v", err)
	}

	// A marriage of A and B: a plan B decides.
	from := time.Date(2020, 6, 1, 0, 0, 0, 0, time.UTC)
	res, err = e.svc.SaveRelationship(ctx, a, RelationshipInput{PersonA: pa, PersonB: pb, Kind: port.RelationshipMarried, ValidFrom: &from})
	if err != nil || res.Plan == nil {
		t.Fatalf("marriage: %+v %v", res, err)
	}
	if pl := res.Plan; pl.Risk != actions.RiskC3 || !pl.Shared || pl.ApprovalsNeeded != 1 || len(res.Me.Household.Relationships) != 1 {
		t.Fatalf("plan %+v", pl.Proposal)
	}
	if err := e.plans.SecondApprove(ctx, b, res.Plan.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, a, res.Plan.ID)
	if st := e.status(t, a, res.Plan.ID); st != actions.StatusExecuted {
		t.Fatalf("status %s", st)
	}
	p := peopleOf(t, e.svc, b)
	partner, rel, ok := p.Partner(pb, time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC))
	if !ok || partner.ID != pa || rel.ConfirmedBy != a.UserID || !rel.ValidFrom.Equal(from) {
		t.Fatalf("partner %+v %+v %v", partner, rel, ok)
	}

	// Correcting it again: UpdateHousehold's confirmation path refuses it now (it is confirmed), the plan is
	// B's to decide; a veto stops it.
	kind := port.RelationshipCohabiting
	_, err = e.svc.UpdateHousehold(ctx, b, HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{{ID: rel.ID, Kind: &kind}}})
	if !isField(err, "confirm_relationships[0].id") {
		t.Fatalf("correct a confirmed marriage alone: %v", err)
	}
	res, err = e.svc.SaveRelationship(ctx, b, RelationshipInput{ID: rel.ID, Kind: kind, ValidFrom: &from})
	if err != nil || res.Plan == nil {
		t.Fatalf("correction: %+v %v", res, err)
	}
	if err := e.plans.Veto(ctx, a, res.Plan.ID, "we are married"); err != nil {
		t.Fatal(err)
	}
	if r := peopleOf(t, e.svc, a).Relationships; r[1].Kind != port.RelationshipMarried {
		t.Fatalf("after the veto %+v", r)
	}
}

// In a household of three, the third member neither confirms nor corrects the couple's migrated relationship:
// only its persons do (as SaveRelationship already holds); one of them confirms it alone.
func TestMigratedRelationshipIsTheCouples(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 3, 0)
	var id uuid.UUID
	if err := e.d.InScope(ctx, h.Owner(), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind, source)
			VALUES ($1, $2, $3, $4, 'married', 'migrated') RETURNING id`, h.Owner().UserID, h.ID, h.AdultPersons[0], h.AdultPersons[1]).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	third := h.Adults[2]
	kind := port.RelationshipCohabiting
	for _, c := range []RelationshipConfirmation{{ID: id}, {ID: id, Kind: &kind}} {
		if _, err := e.svc.UpdateHousehold(ctx, third, HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{c}}); !isField(err, "confirm_relationships[0].id") {
			t.Fatalf("the third member confirms %+v: %v", c, err)
		}
	}
	if _, err := e.svc.SaveRelationship(ctx, third, RelationshipInput{ID: id, Kind: kind}); !isField(err, "person_id") {
		t.Fatalf("the third member corrects it: %v", err)
	}
	me, err := e.svc.UpdateHousehold(ctx, h.Adults[1], HouseholdPatch{ConfirmRelationships: []RelationshipConfirmation{{ID: id}}})
	if err != nil {
		t.Fatal(err)
	}
	if r := me.Household.Relationships[0]; r.Kind != port.RelationshipMarried || r.NeedsConfirmation() || r.ConfirmedBy != h.Adults[1].UserID {
		t.Fatalf("confirmed by one of the couple: %+v", r)
	}
}

// The migrated marriage of a household of two stays any member's to confirm or correct alone, once.
func TestMigratedRelationshipIsCorrectedAlone(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 2, 0)
	var id uuid.UUID
	if err := e.d.InScope(ctx, h.Owner(), func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO household_relationships (owner_id, household_id, person_a, person_b, kind, source)
			VALUES ($1, $2, $3, $4, 'married', 'migrated') RETURNING id`, h.Owner().UserID, h.ID, h.AdultPersons[0], h.AdultPersons[1]).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.SaveRelationship(ctx, h.Adults[1], RelationshipInput{ID: id, Kind: port.RelationshipRegisteredPartner})
	if err != nil || res.Plan != nil {
		t.Fatalf("correct the migrated one: %+v %v", res, err)
	}
	r := res.Me.Household.Relationships[0]
	if r.Kind != port.RelationshipRegisteredPartner || r.NeedsConfirmation() || r.ConfirmedBy != h.Adults[1].UserID {
		t.Fatalf("relationship %+v", r)
	}
}

// A login's birth date is that person's (owner decision 23): the person sets it alone; another member's change is
// a plan the person approves, written once they did; a third member's approval is not theirs, and the database
// refuses the change without the plan.
func TestBirthDateOfALoginIsTheirs(t *testing.T) {
	e := inviteSetup(t)
	ctx := context.Background()
	h := e.d.SeedHouseholdN(t, 3, 0)
	a, b, c := h.Adults[0], h.Adults[1], h.Adults[2]
	pb := h.AdultPersons[1]
	birth := time.Date(1990, 3, 4, 0, 0, 0, 0, time.UTC)
	birthOf := func() *time.Time {
		t.Helper()
		p, ok := peopleOf(t, e.svc, a).Person(pb)
		if !ok {
			t.Fatal("B's person is gone")
		}
		return p.BirthDate
	}

	// A sets B's birth date: a plan, nothing written.
	res, err := e.svc.UpdatePerson(ctx, a, pb, PersonPatch{BirthDate: &birth})
	if err != nil || res.Plan == nil || res.Plan.Risk != actions.RiskC3 || !res.Plan.Shared {
		t.Fatalf("A sets B's birth date: %+v %v", res.Plan, err)
	}
	if birthOf() != nil {
		t.Fatal("written before B approved")
	}
	// C approves: the quorum may be met, but the plan is B's; its execution refuses and writes nothing.
	if err := e.plans.SecondApprove(ctx, c, res.Plan.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, a, res.Plan.ID); st == actions.StatusApproved {
		e.execute(t, a, res.Plan.ID)
	}
	if birthOf() != nil {
		t.Fatal("written with a third member's approval")
	}
	// Again, B approves: written.
	res, err = e.svc.UpdatePerson(ctx, a, pb, PersonPatch{BirthDate: &birth})
	if err != nil || res.Plan == nil {
		t.Fatalf("again: %+v %v", res.Plan, err)
	}
	if err := e.plans.SecondApprove(ctx, b, res.Plan.ID); err != nil {
		t.Fatal(err)
	}
	e.execute(t, a, res.Plan.ID)
	if st := e.status(t, a, res.Plan.ID); st != actions.StatusExecuted {
		t.Fatalf("status %s", st)
	}
	if d := birthOf(); d == nil || !d.Equal(birth) {
		t.Fatalf("birth date %v", d)
	}
	// The same date again is no plan; clearing it is one.
	if res, err := e.svc.UpdatePerson(ctx, a, pb, PersonPatch{BirthDate: &birth}); err != nil || res.Plan != nil {
		t.Fatalf("the same date: %+v %v", res.Plan, err)
	}
	if res, err := e.svc.UpdatePerson(ctx, c, pb, PersonPatch{ClearBirthDate: true}); err != nil || res.Plan == nil {
		t.Fatalf("clear B's birth date: %+v %v", res.Plan, err)
	}
	// B changes their own at once.
	own := birth.AddDate(0, 0, 1)
	if res, err := e.svc.UpdatePerson(ctx, b, pb, PersonPatch{BirthDate: &own}); err != nil || res.Plan != nil {
		t.Fatalf("B's own: %+v %v", res.Plan, err)
	}
	if d := birthOf(); d == nil || !d.Equal(own) {
		t.Fatalf("B's own birth date %v", d)
	}
	// The database: A cannot write B's birth date directly; A's own, and a person without a login, stay open.
	err = e.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE household_persons SET birth_date = '1980-01-01' WHERE id = $1`, pb)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "birth date") {
		t.Fatalf("A writes B's birth date: %v", err)
	}
	err = e.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE household_persons SET birth_date = '1980-01-01' WHERE id = $1`, h.AdultPersons[0])
		return err
	})
	if err != nil {
		t.Fatalf("A's own: %v", err)
	}
}
