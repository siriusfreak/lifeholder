package example

import (
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// plugintestScope is a member of no database: for the tests that never reach one.
func plugintestScope() scope.Scope { return scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()} }
