package agent

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type failingPersons struct{}

func (failingPersons) People(context.Context, scope.Scope) (identport.People, error) {
	return identport.People{}, errors.New("down")
}

// The household sentence counts the persons through identity's port, a login without a person
// still as an adult; a failing port leaves the turn's own counts.
func TestHouseholdPeopleFromThePort(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	people := identport.FixedPeople{Persons: []identport.Person{{ID: uuid.New(), Kind: identport.PersonAdult},
		{ID: uuid.New(), Kind: identport.PersonAdult}, {ID: uuid.New(), Kind: identport.PersonChild}}}
	s := &Service{persons: people, logger: slog.New(slog.DiscardHandler)}
	p := prefs{Household: household{Adults: 7, Children: 7, Country: "DE"}, loginsWithoutPerson: 1}
	s.householdPeople(context.Background(), sc, &p)
	if p.Household != (household{Adults: 3, Children: 1, Country: "DE"}) {
		t.Fatalf("from the port: %+v", p.Household)
	}
	s.persons = failingPersons{}
	p = prefs{Household: household{Adults: 2}}
	s.householdPeople(context.Background(), sc, &p)
	if p.Household != (household{Adults: 2}) {
		t.Fatalf("a failing port: %+v", p.Household)
	}
}
