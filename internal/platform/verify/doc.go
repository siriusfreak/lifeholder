// Package verify is the platform side of `lifeholder verify` (ADR 0011 §3): a read-only snapshot of
// what the application computes, as canonical JSON, and the comparison of two snapshots against an
// allowlist of expected differences. The rehearsal of a schema-changing release takes snapshot A
// with the current image, migrates a restored dump with the new image, takes snapshot B and diffs
// them; it starts the current image again for a third snapshot (the rollback check).
//
// # Read-only
//
// Open connects the app and system pools with default_transaction_read_only=on and checks it:
// every transaction is read-only on the server, so a read path that writes (a job queued, an event
// published, a cache row stored) fails with SQLSTATE 25006 instead of changing the copy being
// compared. The system role lists the households and members (ids only) and reads the migration
// ledgers; every section is computed in a member's scope, as that member would see it. A read path
// that logs such a refusal and goes on (Refusals) fails its section like an error does: its
// figures are not what the server computes.
//
// # Snapshot layout
//
//	{
//	  "format": 1,
//	  "as_of": "2026-12-25T11:00:00Z",
//	  "ledgers": {"goose_db_version": {"latest": "…", "versions": {"…": "applied"}}, "river_migration": {…}},
//	  "households": {
//	    "<household id>": {
//	      "<household section>": …,
//	      "members": {"<user id>": {"<member section>": …}}
//	    }
//	  }
//	}
//
// The sections are the composition root's (server/cmd_verify.go): this package knows no
// module. Collections are objects keyed by a stable id wherever a list's order is not part of the
// result, so a difference points at the record, not at a shifted index. Value turns the modules'
// results into the tree (see there for the conversions); Bookkeeping fields are left out. A section
// that fails (an error, a logged refusal, a panic) holds {"error": "…"}, or its parts that worked
// with the failed ones marked so, and the command exits non-zero after writing the snapshot.
//
// # Comparing
//
// Diff lists the leaves that differ as JSON Pointers; an Allowlist (YAML, see Allowlist) explains
// the expected ones and Report lists the rest. Both snapshots must be taken with the same --at.
package verify
