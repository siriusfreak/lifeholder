package dbtest

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Scoped is any database that runs fn in a member's scope (*DB, db.Pools, a module's view).
type Scoped interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// MCPToken adds an interactive MCP token of s that may read, plan and apply, and returns its id:
// the token an MCP plan names (actions.MCPRef). A plan naming a token its author does not have
// goes to the app, so tests that apply MCP plans need a real one.
func MCPToken(t testing.TB, db Scoped, s scope.Scope) string {
	t.Helper()
	var id string
	ctx := context.Background()
	if err := db.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO mcp_tokens (owner_id, household_id, name, token_hash, hint, scopes, mode, allow_write)
			VALUES ($1, $2, 'Test', sha256(gen_random_uuid()::text::bytea), 'test', $3, 'interactive', true) RETURNING id::text`,
			s.UserID, s.HouseholdID, []string{"records:read", "records:plan", "records:apply"}).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}
