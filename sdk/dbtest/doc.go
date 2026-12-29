// Package dbtest gives tests a per-test database cloned from a migrated template, connected as
// lifeholder_app, plus AssertIsolation for RLS checks. Tests skip when LIFEHOLDER_TEST_DATABASE_URL
// is unset.
//
// Stability: experimental
package dbtest
