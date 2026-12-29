package server

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

func TestMigrateCommandArguments(t *testing.T) {
	none := func(string) string { return "" }
	for _, tc := range []struct {
		args []string
		ok   bool
		code int
		err  string
	}{
		{args: nil},
		{args: []string{"verify"}},
		{args: []string{"migrate"}, ok: true, code: 2, err: migrateUsage},
		{args: []string{"migrate", "up"}, ok: true, code: 2, err: migrateUsage},
		{args: []string{"migrate", "status", "extra"}, ok: true, code: 2, err: migrateUsage},
		{args: []string{"migrate", "status", "-x"}, ok: true, code: 2},
		{args: []string{"migrate", "status", "-h"}, ok: true, code: 0, err: migrateUsage},
		{args: []string{"migrate", "status"}, ok: true, code: 1, err: "DATABASE_URL is not set"},
	} {
		var out, errOut bytes.Buffer
		code, ok := runMigrateCommand(context.Background(), tc.args, none, &out, &errOut)
		if ok != tc.ok || code != tc.code {
			t.Errorf("%q: code %d ok %v, want %d %v (stderr %q)", tc.args, code, ok, tc.code, tc.ok, errOut.String())
		}
		if tc.err != "" && !strings.Contains(errOut.String(), tc.err) {
			t.Errorf("%q: stderr %q lacks %q", tc.args, errOut.String(), tc.err)
		}
	}
}

func TestMigrateStatusReadsTheLedger(t *testing.T) {
	d := dbtest.New(t)
	env := func(k string) string {
		if k == "DATABASE_URL" {
			return d.AppDSN
		}
		return ""
	}
	for _, verbose := range []bool{false, true} {
		args := []string{"migrate", "status"}
		if verbose {
			args = append(args, "-v")
		}
		var out, errOut bytes.Buffer
		code, ok := runMigrateCommand(context.Background(), args, env, &out, &errOut)
		if !ok || code != 0 {
			t.Fatalf("%q: code %d ok %v, stderr %q", args, code, ok, errOut.String())
		}
		got := out.String()
		if !strings.HasPrefix(got, "LEDGER") || !strings.Contains(got, "goose_db_version") {
			t.Fatalf("%q: no ledger table in\n%s", args, got)
		}
		if strings.Contains(got, "pending") || strings.Contains(got, "unknown ") {
			t.Errorf("%q: a migrated database lists pending or unknown versions:\n%s", args, got)
		}
		if applied := strings.Contains(got, ": applied "); applied != verbose {
			t.Errorf("%q: applied versions listed = %v, want %v", args, applied, verbose)
		}
	}
}
