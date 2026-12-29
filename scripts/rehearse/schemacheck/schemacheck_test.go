package schemacheck

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// The DSNs of the rehearsal's scratch database, set by rehearse.sh: the app role (db.Open checks
// it cannot bypass RLS) and the system role the check queries the catalogue with.
const (
	envAppDSN    = "REHEARSE_APP_DSN"
	envSystemDSN = "REHEARSE_SYSTEM_DSN"
)

// TestRehearsalSchema is SchemaRLSCheck on the upgraded copy: every table with owner_id has
// forced RLS and a policy for each command the app role holds, the system role holds no more than
// the fan-out columns, and nobody but the owner writes the migration bookkeeping. A fresh database
// passing archtest's TestSchemaRLS says nothing about one that took the production's path, with
// its out-of-order history and its grants from earlier releases.
func TestRehearsalSchema(t *testing.T) {
	app, system := os.Getenv(envAppDSN), os.Getenv(envSystemDSN)
	if app == "" || system == "" {
		t.Skipf("%s and %s are unset: run by scripts/rehearse/rehearse.sh", envAppDSN, envSystemDSN)
	}
	ctx := context.Background()
	pools, err := db.Open(ctx, app, system, slog.New(slog.DiscardHandler), db.Options{AppMaxConns: 2, SystemMaxConns: 2})
	if err != nil {
		t.Fatalf("open the rehearsal database: %v", err)
	}
	t.Cleanup(pools.Close)
	// archtest's moduleAllowlist is empty today; a module that adds a table without owner_id
	// lists it there and here.
	dbtest.SchemaRLSCheck(t, &dbtest.DB{Pools: pools}, nil)
}
