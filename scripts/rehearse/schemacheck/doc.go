// Package schemacheck runs the schema contract of §9.1 (dbtest.SchemaRLSCheck) against the
// restored and migrated database of a rehearsal (docs/operations/rehearsal.md), not against a
// fresh test database. scripts/rehearse/rehearse.sh runs its one test with the DSNs of the scratch
// database; without them the test skips, so `go test ./...` passes over it. It has no production
// code.
package schemacheck
