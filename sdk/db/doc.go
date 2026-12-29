// Package db owns the pgx pools, migrations (River first, then goose with timestamp versions) and
// the scoped transaction helpers InScope and AsSystem. Modules never receive a raw pool, so
// row-level security always sees app.user_id and app.household_id.
//
// Stability: experimental
package db
