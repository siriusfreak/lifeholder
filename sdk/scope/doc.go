// Package scope defines Scope{UserID, HouseholdID}, the identity every user-data read and write
// runs under, and its context helpers.
//
// Households are the tenant boundary: row-level security and the LLM budget (per household and
// day) follow the scope. What is still installation-wide, and so must not be read as per household
// yet:
//
//   - a person belongs to one household of the installation: users.email and the OIDC subject are
//     unique across all households, not per household;
//   - the system role (db.AsSystem, BYPASSRLS) and the jobs that fan out with it see every
//     household: they may read ids only and enqueue scoped jobs, and its grants keep it from writing
//     tables with an owner (dbtest.SchemaRLSCheck), but a bug on that path is not stopped by RLS;
//   - the clock and calendar: one time zone (HOUSEHOLD_TZ) starts every household's day.
//
// Stability: experimental
package scope
