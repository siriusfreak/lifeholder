package server

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

const migrateUsage = "usage: lifeholder migrate status [-v]"

// runMigrateCommand is `lifeholder migrate status [-v]` (ADR 0003, M1): every migration ledger of
// this binary with its applied, pending and unknown versions (-v lists the applied ones too). It
// reads the ledgers on DATABASE_URL, the app role, in a read-only transaction: it creates nothing,
// needs no owner DSN and loads no other configuration. The sources are the core's and every compiled
// pack's and plugin's, enabled or not: a disabled unit's ledger stays in the database.
func runMigrateCommand(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) (code int, ok bool) {
	if len(args) == 0 || args[0] != "migrate" {
		return 0, false
	}
	if len(args) < 2 || args[1] != "status" {
		fmt.Fprintln(stderr, migrateUsage)
		return 2, true
	}
	fs := flag.NewFlagSet("migrate status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	verbose := fs.Bool("v", false, "also list the applied versions")
	fs.Usage = func() {
		fmt.Fprintln(stderr, migrateUsage)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args[2:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, true
		}
		return 2, true
	}
	if fs.NArg() != 0 {
		fmt.Fprintln(stderr, migrateUsage)
		return 2, true
	}
	dsn := getenv("DATABASE_URL")
	if dsn == "" {
		fmt.Fprintln(stderr, "migrate status: DATABASE_URL is not set")
		return 1, true
	}
	comps := allComponents(plugin.Registered())
	var packIDs []string
	for _, m := range pack.Compiled() {
		packIDs = append(packIDs, m.ID)
	}
	all := func(string) bool { return true }
	if err := db.RunStatus(ctx, dsn, migrationSources(comps, all, packIDs), stdout, *verbose); err != nil {
		fmt.Fprintln(stderr, "migrate status:", err)
		return 1, true
	}
	return 0, true
}
