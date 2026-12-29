// Package statements is finance's extension point for statement file formats (roadmap X7): the
// format a plugin contributes (StatementFormat, its layouts in the schema of the packs' statement
// profiles and an optional finish step in Go), the statement that step completes, and ReadStatement
// for a plugin's tests.
//
// Its declarations moved here from internal/finance (roadmap F10b), with the readers they stand on
// (CAMT.053, MT940, the CSV and spreadsheet layouts): finance builds its importers from them and
// aliases them for the module and the core; the installed pack's MT940 dialect is handed in
// (UseInstalledMT940).
//
// Stability: experimental
package statements
